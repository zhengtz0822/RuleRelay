package main

import (
	"context"
	"crypto/sha256"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPresence(t *testing.T) {
	token := strings.Repeat("3c", 32)
	t.Setenv("TEST_PRESENCE_TOKEN", token)
	access := relayAccess{ID: 1, Name: "配发令牌的参与者"}
	events := make(chan presenceEvent, 8)
	server, certPath := startTestRelay(t, newRelayHandler(map[[32]byte]relayAccess{
		sha256.Sum256([]byte(token)): access,
	}, func(event presenceEvent) { events <- event }))
	link, err := newRelayLink(relayConnection{
		Address: server.Listener.Addr().String(), CAFile: certPath, TokenEnv: "TEST_PRESENCE_TOKEN",
	}, &net.Dialer{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{TLSClientConfig: link.dialer.Config}
	t.Cleanup(transport.CloseIdleConnections)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Starting an idle client produces a presence report before any application connects.
	go link.runPresence(ctx, presenceFields{})
	expectEvent := func(nickname, system string) {
		t.Helper()
		select {
		case event := <-events:
			if event.ParticipantID != access.ID || event.Participant != access.Name || event.IP != "127.0.0.1" ||
				event.Nickname != nickname || event.System != system || len(event.Session) != 32 || event.LastSeen == 0 {
				t.Fatalf("invalid presence event: %+v", event)
			}
		case <-ctx.Done():
			t.Fatal("did not receive presence event")
		}
	}
	expectEvent("", "")
	post := func(authorization, body string) int {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+presencePath, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Proxy-Authorization", "Bearer "+authorization)
		request.Header.Set("X-Forwarded-For", "192.0.2.1")
		response, err := transport.RoundTrip(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		return response.StatusCode
	}
	body := `{"session":"00112233445566778899aabbccddeeff","nickname":" 小林 ","system":"Windows 10.0.22631"}`
	if status := post(strings.Repeat("ab", 32), body); status != http.StatusProxyAuthRequired {
		t.Fatalf("unauthorized report returned HTTP %d", status)
	}
	if status := post(token, strings.Replace(body, " 小林 ", `小林\n另一个身份`, 1)); status != http.StatusBadRequest {
		t.Fatalf("control characters returned HTTP %d", status)
	}
	if status := post(token, body); status != http.StatusNoContent {
		t.Fatalf("presence returned HTTP %d", status)
	}
	expectEvent("小林", "Windows 10.0.22631")
	select {
	case event := <-events:
		t.Fatalf("rejected or duplicate report emitted an event: %+v", event)
	default:
	}
}
