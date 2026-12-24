package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"rule-relay/internal/wire"
	"rule-relay/server/receiver"
	"rule-relay/server/web"
)

func main() {
	if serviceMode() {
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, func() {}); err != nil {
		log.Fatal(err)
	}
}
func run(ctx context.Context, ready func()) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir := flag.String("data", filepath.Join(filepath.Dir(exe), "receiver-data"), "private data directory")
	admin := flag.String("admin", "127.0.0.1:9080", "loopback management address")
	legacy := flag.String("migrate", "", "import legacy desktop data into a fresh receiver")
	config := flag.String("config", "", "legacy static relay.json (no web admin)")
	token := flag.Bool("new-token", false, "print a new token and exit")
	cert := flag.String("new-cert", "", "generate PEM files for a hostname and exit")
	certFile := flag.String("cert", "relay-cert.pem", "certificate filename")
	keyFile := flag.String("key", "relay-key.pem", "private key filename")
	flag.Parse()
	if flag.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	if *token {
		b := make([]byte, 32)
		rand.Read(b)
		fmt.Println(hex.EncodeToString(b))
		return nil
	}
	if *cert != "" {
		return receiver.CreateCertificate(*cert, *certFile, *keyFile)
	}
	if *config != "" {
		cfg, accounts, err := receiver.LoadConfig(*config)
		if err != nil {
			return err
		}
		pair, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
		if err != nil {
			return err
		}
		server := wire.HTTPServer(cfg.Listen, receiver.StaticHandler(accounts, receiver.PrintPresence))
		server.TLSConfig.Certificates = []tls.Certificate{pair}
		return server.ListenAndServeTLS("", "")
	}
	addr, err := netip.ParseAddrPort(*admin)
	if err != nil || !addr.Addr().IsLoopback() {
		return errors.New("管理端仅允许回环地址")
	}
	site, err := web.Site()
	if err != nil {
		return errors.New("缺少管理页面，请先在 web 目录构建前端")
	}
	ln, err := net.Listen("tcp", *admin)
	if err != nil {
		return err
	}
	defer ln.Close()
	path, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	s, err := receiver.Open(path, *legacy)
	if err != nil {
		return err
	}
	defer s.Close()
	host := ln.Addr().String()
	server := wire.HTTPServer(host, s.Admin(host, site))
	server.ReadTimeout = 10 * time.Second
	server.WriteTimeout = 20 * time.Second
	ready()
	log.Printf("RuleRelay 管理页 http://%s", host)
	go func() { <-ctx.Done(); server.Close() }()
	err = server.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
