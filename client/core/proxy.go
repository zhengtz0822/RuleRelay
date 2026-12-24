package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"rule-relay/internal/wire"
	"sync/atomic"
	"time"
)

const handshakeTimeout = 10 * time.Second

func newHTTPServer(a string, h http.Handler) *http.Server { return wire.HTTPServer(a, h) }

type relayLink struct {
	version     atomic.Pointer[string]
	updated     chan struct{}
	address     string
	dialAddress string
	token       string
	dialer      *tls.Dialer
}

func newClientHandler(config clientConfig) (http.Handler, *relayLink, error) {
	dialer := &net.Dialer{Timeout: handshakeTimeout}
	var link *relayLink
	if config.Relay.Address != "" {
		var err error
		link, err = newRelayLink(config.Relay, dialer)
		if err != nil {
			return nil, nil, err
		}
	}
	dialTarget := func(ctx context.Context, destination target) (net.Conn, error) {
		if config.route(destination) == relay {
			connection, err := link.dial(ctx, destination)
			if err != nil {
				log.Printf("relay connection to %s failed: %v", destination, err)
			}
			return connection, err
		}
		return dialer.DialContext(ctx, "tcp", destination.String())
	}
	forwardHTTP := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			// The destination policy uses the authority. Preserve the application's query.
			request.Out.URL.RawQuery = request.In.URL.RawQuery
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _ string, address string) (net.Conn, error) {
				destination, err := parseTarget(address)
				if err != nil {
					return nil, err
				}
				return dialTarget(ctx, destination)
			},
			DisableCompression:    true,
			MaxIdleConns:          32,
			IdleConnTimeout:       60 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "upstream HTTP request failed", http.StatusBadGateway)
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var destination target
		var err error
		if r.Method == http.MethodConnect {
			destination, err = wire.ConnectTarget(r)
		} else {
			destination, err = httpTarget(r.URL)
		}
		if err != nil {
			http.Error(w, "expected CONNECT host:port or an absolute http:// URL", http.StatusBadRequest)
			return
		}
		path := config.route(destination)
		log.Printf("%s %s", path, destination)
		if path == block {
			http.Error(w, "blocked by client rule", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodConnect {
			wire.ServeTunnel(w, r, destination, dialTarget)
			return
		}
		r.URL.Host = destination.String()
		forwardHTTP.ServeHTTP(w, r)
	}), link, nil
}

func httpTarget(u *url.URL) (target, error) {
	if u.Scheme != "http" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return target{}, errors.New("invalid HTTP proxy URL")
	}
	address := u.Host
	if u.Port() == "" {
		address += ":80"
	}
	return parseTarget(address)
}

func newRelayLink(config relayConnection, dialer *net.Dialer) (*relayLink, error) {
	token, err := wire.ReadToken(config.TokenEnv)
	if err != nil {
		return nil, err
	}
	var roots *x509.CertPool
	if config.CAFile != "" {
		data, err := os.ReadFile(config.CAFile)
		if err != nil {
			return nil, err
		}
		roots = x509.NewCertPool()
		if !roots.AppendCertsFromPEM(data) {
			return nil, errors.New("relay.caFile contains no PEM certificate")
		}
	}
	serverName := config.ServerName
	if serverName == "" {
		server, err := parseTarget(config.Address)
		if err != nil {
			return nil, err
		}
		serverName = server.Host
	}
	tlsDialer := &tls.Dialer{
		NetDialer: dialer,
		Config:    &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13, ServerName: serverName},
	}
	address := config.Address
	if config.dialAddress != "" {
		address = config.dialAddress
	}
	return &relayLink{updated: make(chan struct{}, 1), address: config.Address, dialAddress: address, token: token, dialer: tlsDialer}, nil
}

func (link *relayLink) dial(ctx context.Context, destination target) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	connection, err := link.dialer.DialContext(ctx, "tcp", link.dialAddress)
	if err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	if err := connection.SetDeadline(deadline); err != nil {
		connection.Close()
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { connection.Close() })
	request := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Host: destination.String()},
		Header: http.Header{"Proxy-Authorization": {"Bearer " + link.token}},
	}
	reader := bufio.NewReader(connection)
	err = request.Write(connection)
	if err == nil {
		var response *http.Response
		response, err = http.ReadResponse(reader, request)
		if err == nil && response.StatusCode != http.StatusOK {
			err = fmt.Errorf("relay refused CONNECT with HTTP %d", response.StatusCode)
		}
	}
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = connection.SetDeadline(time.Time{})
	}
	if err != nil {
		connection.Close()
		return nil, err
	}
	return &wire.BufferedConnection{Conn: connection, Reader: reader}, nil
}
