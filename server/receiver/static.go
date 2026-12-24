package receiver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"rule-relay/internal/wire"
	"strings"
	"sync"
	"time"
)

type target = wire.Target
type rule = wire.Rule
type Report = wire.Report

const (
	relay = wire.Relay
	block = wire.Block
)

type Client struct {
	Name     string            `json:"name"`
	TokenEnv string            `json:"tokenEnv"`
	Targets  map[string]string `json:"targets"`
}

type Access struct {
	ID      int
	Name    string
	Targets map[target]target
	Rules   []rule
}

type Config struct {
	Listen      string   `json:"listen"`
	TLSCertFile string   `json:"tlsCertFile"`
	TLSKeyFile  string   `json:"tlsKeyFile"`
	Clients     []Client `json:"clients"`
	Rules       []rule   `json:"rules"`
}

func (access Access) Upstream(destination target) (target, bool) {
	upstream, mapped := access.Targets[destination]
	if len(access.Rules) == 0 {
		return upstream, mapped
	}
	if wire.Route(access.Rules, destination, block) != relay {
		return target{}, false
	}
	if mapped {
		return upstream, true
	}
	return destination, true
}

func LoadConfig(path string) (Config, map[[32]byte]Access, error) {
	config := Config{Listen: "127.0.0.1:9443"}
	if err := wire.ReadConfig(path, &config); err != nil {
		return config, nil, err
	}
	listen, err := wire.ParseTarget(config.Listen)
	if err != nil {
		return config, nil, fmt.Errorf("listen: %w", err)
	}
	config.Listen = listen.String()
	if config.TLSCertFile == "" || config.TLSKeyFile == "" {
		return config, nil, errors.New("tlsCertFile and tlsKeyFile are required")
	}
	config.TLSCertFile = wire.RelativeTo(path, config.TLSCertFile)
	config.TLSKeyFile = wire.RelativeTo(path, config.TLSKeyFile)
	if len(config.Clients) == 0 {
		return config, nil, errors.New("at least one authorized client is required")
	}
	hasRelayRule := false
	for index, entry := range config.Rules {
		entry, err := wire.NormalizeRule(entry)
		if err != nil {
			return config, nil, fmt.Errorf("relay rule %d: %w", index+1, err)
		}
		config.Rules[index] = entry
		hasRelayRule = hasRelayRule || entry.Action == relay
	}
	clients := make(map[[32]byte]Access, len(config.Clients))
	for index, entry := range config.Clients {
		token, err := wire.ReadToken(entry.TokenEnv)
		if err != nil {
			return config, nil, fmt.Errorf("client %d: %w", index+1, err)
		}
		digest := sha256.Sum256([]byte(token))
		if _, exists := clients[digest]; exists || (!hasRelayRule && len(entry.Targets) == 0) {
			return config, nil, fmt.Errorf("client %d: expected a unique token and at least one target", index+1)
		}
		targets := make(map[target]target, len(entry.Targets))
		for requested, upstream := range entry.Targets {
			destination, err := wire.ParseTarget(requested)
			if err != nil {
				return config, nil, fmt.Errorf("client %d target: %w", index+1, err)
			}
			backend, err := wire.ParseTarget(upstream)
			if err != nil {
				return config, nil, fmt.Errorf("client %d upstream: %w", index+1, err)
			}
			if _, exists := targets[destination]; exists {
				return config, nil, fmt.Errorf("client %d: duplicate target %s", index+1, destination)
			}
			targets[destination] = backend
		}
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = fmt.Sprintf("Client %d", index+1)
		}
		if !wire.ValidText(name, 64) {
			return config, nil, fmt.Errorf("client %d: invalid participant name", index+1)
		}
		clients[digest] = Access{ID: index + 1, Name: name, Targets: targets, Rules: config.Rules}
	}
	return config, clients, nil
}
func StaticHandler(clients map[[32]byte]Access, reportPresence func(PresenceEvent)) http.Handler {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	slots := make(chan struct{}, 128)
	acceptPresence := PresenceHandler(reportPresence)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isPresence := r.Method == http.MethodPost && r.RequestURI == wire.PresencePath
		if !isPresence && r.Method != http.MethodConnect {
			w.Header().Set("Allow", "CONNECT, POST")
			http.Error(w, "CONNECT or POST /presence required", http.StatusMethodNotAllowed)
			return
		}
		header := r.Header.Values("Proxy-Authorization")
		if len(header) != 1 || !strings.HasPrefix(header[0], "Bearer ") || len(header[0]) != 7+64 {
			RequestToken(w)
			return
		}
		access, authorized := clients[sha256.Sum256([]byte(header[0][7:]))]
		if !authorized {
			RequestToken(w)
			return
		}
		if isPresence {
			acceptPresence(w, r, access)
			return
		}
		destination, err := wire.ConnectTarget(r)
		if err != nil {
			http.Error(w, "expected CONNECT host:port", http.StatusBadRequest)
			return
		}
		upstream, allowed := access.Upstream(destination)
		if !allowed {
			http.Error(w, "target is not allowed for this token", http.StatusForbidden)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "relay is at connection capacity", http.StatusServiceUnavailable)
			return
		}
		log.Printf("relay %s -> %s", destination, upstream)
		wire.ServeTunnel(w, r, upstream, func(ctx context.Context, address target) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp", address.String())
		})
	})
}

func RequestToken(w http.ResponseWriter) {
	w.Header().Set("Proxy-Authenticate", `Bearer realm="rule-relay"`)
	http.Error(w, "valid relay token required", http.StatusProxyAuthRequired)
}

type PresenceEvent struct {
	Version       string `json:"version"`
	ParticipantID int    `json:"participantId"`
	Participant   string `json:"participant"`
	IP            string `json:"ip"`
	LastSeen      int64  `json:"lastSeen"`
	Report
}

func PresenceHandler(reportEvent func(PresenceEvent)) func(http.ResponseWriter, *http.Request, Access) {
	type rateWindow struct {
		started time.Time
		count   int
	}
	var mu sync.Mutex
	windows := make(map[int]rateWindow)
	return func(w http.ResponseWriter, r *http.Request, access Access) {
		controller := http.NewResponseController(w)
		if err := controller.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			http.Error(w, "presence read unavailable", http.StatusServiceUnavailable)
			return
		}
		defer controller.SetReadDeadline(time.Time{})
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		decoder.DisallowUnknownFields()
		var report Report
		var extra any
		if err := decoder.Decode(&report); err != nil || decoder.Decode(&extra) != io.EOF || !report.Fields.Normalize() {
			http.Error(w, "invalid presence report", http.StatusBadRequest)
			return
		}
		if session, err := hex.DecodeString(report.Session); err != nil || len(session) != 16 {
			http.Error(w, "invalid presence session", http.StatusBadRequest)
			return
		}
		address, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "invalid peer address", http.StatusBadRequest)
			return
		}
		now := time.Now()
		mu.Lock()
		window := windows[access.ID]
		if now.Sub(window.started) >= wire.PresenceInterval {
			window = rateWindow{started: now}
		}
		allowed := window.count < 16
		if allowed {
			window.count++
			windows[access.ID] = window
		}
		mu.Unlock()
		if !allowed {
			http.Error(w, "too many presence reports", http.StatusTooManyRequests)
			return
		}
		if reportEvent != nil {
			reportEvent(PresenceEvent{
				Version: r.Header.Get("X-Rule-Version"), ParticipantID: access.ID, Participant: access.Name, IP: address, LastSeen: now.Unix(), Report: report,
			})
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func PrintPresence(event PresenceEvent) {
	if data, err := json.Marshal(event); err == nil {
		fmt.Fprintf(os.Stdout, "rule-relay:presence %s\n", data)
	}
}
