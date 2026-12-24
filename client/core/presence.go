package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"rule-relay/internal/wire"
	"time"
)

type presenceFields = wire.Fields

const presenceInterval = wire.PresenceInterval
const presencePath = wire.PresencePath

func (link *relayLink) runPresence(ctx context.Context, fields presenceFields) {
	var session [16]byte
	rand.Read(session[:])
	report := wire.Report{Session: hex.EncodeToString(session[:]), Fields: fields}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return link.dialer.NetDialer.DialContext(ctx, network, link.dialAddress)
		},
		TLSClientConfig: link.dialer.Config.Clone(),
		IdleConnTimeout: 25 * time.Second,
	}
	defer transport.CloseIdleConnections()
	ticker := time.NewTicker(presenceInterval)
	defer ticker.Stop()
	var online bool
	for first := true; ; first = false {
		requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := link.postPresence(requestCtx, transport, report)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if current := err == nil; first || current != online {
			online = current
			if err == nil {
				log.Print("relay acknowledged client presence")
			} else {
				log.Printf("relay presence unavailable: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-link.updated:
		}
	}
}

func (link *relayLink) postPresence(ctx context.Context, transport http.RoundTripper, report wire.Report) error {
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+link.address+presencePath, bytes.NewReader(data))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Proxy-Authorization", "Bearer "+link.token)
	if v := link.version.Load(); v != nil {
		request.Header.Set("X-Rule-Version", *v)
	}
	response, err := transport.RoundTrip(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		return fmt.Errorf("HTTP %d", response.StatusCode)
	}
	return nil
}
