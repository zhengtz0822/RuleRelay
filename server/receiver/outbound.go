package receiver

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/net/proxy"
	"rule-relay/internal/wire"
)

type stream struct {
	net.Conn
	peerID                int
	exitName              string
	service               *Service
	auth                  [32]byte
	destination, upstream target
	cancel                context.CancelFunc
	up, down              int64
}

func (c *stream) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.down += int64(n)
	c.service.down.Add(int64(n))
	return n, err
}
func (c *stream) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.up += int64(n)
	c.service.up.Add(int64(n))
	return n, err
}
func (c *stream) CloseWrite() error {
	if w, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return c.Close()
}
func validateProxy(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "socks5" && u.Scheme != "http") {
		return errors.New("出口仅支持 http://主机:端口 或 socks5://主机:端口")
	}
	_, err = wire.ParseTarget(u.Host)
	return err
}
func dialOutbound(ctx context.Context, address, raw string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	d := &net.Dialer{}
	if raw == "" {
		return d.DialContext(ctx, "tcp", address)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "socks5" {
		p, err := proxy.SOCKS5("tcp", u.Host, nil, d)
		if err != nil {
			return nil, err
		}
		return p.(proxy.ContextDialer).DialContext(ctx, "tcp", address)
	}
	c, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	c.SetDeadline(deadline)
	req := &http.Request{Method: "CONNECT", URL: &url.URL{Host: address}}
	if err = req.Write(c); err != nil {
		c.Close()
		return nil, err
	}
	reader := bufio.NewReader(c)
	res, err := http.ReadResponse(reader, req)
	if err != nil {
		c.Close()
		return nil, err
	}
	if res.StatusCode != 200 {
		c.Close()
		return nil, fmt.Errorf("HTTP 出口返回 %d", res.StatusCode)
	}
	c.SetDeadline(time.Time{})
	return &wire.BufferedConnection{Conn: c, Reader: reader}, nil
}
