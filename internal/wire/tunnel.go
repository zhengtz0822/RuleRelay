package wire

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"time"
)

const handshakeTimeout = 10 * time.Second

type DialTarget func(context.Context, Target) (net.Conn, error)

func HTTPServer(address string, handler http.Handler) *http.Server {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	return &http.Server{
		Addr:              address,
		Handler:           handler,
		Protocols:         protocols,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS13},
	}
}

func ConnectTarget(r *http.Request) (Target, error) {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return Target{}, errors.New("CONNECT request cannot have a body")
	}
	return ParseTarget(r.RequestURI)
}

type BufferedConnection struct {
	net.Conn
	Reader *bufio.Reader
}

func (c *BufferedConnection) Read(data []byte) (int, error) {
	return c.Reader.Read(data)
}

func (c *BufferedConnection) CloseWrite() error {
	if writer, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return writer.CloseWrite()
	}
	return c.Close()
}

func ServeTunnel(w http.ResponseWriter, r *http.Request, destination Target, dial DialTarget) {
	upstream, err := dial(r.Context(), destination)
	if err != nil {
		http.Error(w, "upstream connection failed", http.StatusBadGateway)
		return
	}
	defer upstream.Close()
	client, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "CONNECT requires HTTP/1.1", http.StatusHTTPVersionNotSupported)
		return
	}
	defer client.Close()
	stop := context.AfterFunc(r.Context(), func() { client.Close(); upstream.Close() })
	defer stop()
	if err := client.SetDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		return
	}
	if _, err := buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := buffered.Flush(); err != nil {
		return
	}
	if err := client.SetDeadline(time.Time{}); err != nil {
		return
	}
	Splice(&BufferedConnection{Conn: client, Reader: buffered.Reader}, upstream)
}

func Splice(left, right net.Conn) {
	copyStream := func(destination, source net.Conn) {
		if _, err := io.Copy(destination, source); err == nil {
			if writer, ok := destination.(interface{ CloseWrite() error }); ok && writer.CloseWrite() == nil {
				return
			}
		}
		left.Close()
		right.Close()
	}
	finished := make(chan struct{})
	go func() {
		copyStream(left, right)
		close(finished)
	}()
	copyStream(right, left)
	<-finished
}
