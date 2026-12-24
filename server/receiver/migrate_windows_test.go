package receiver

import (
	"encoding/base64"
	"encoding/json"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"
)

func TestDesktopMigration(t *testing.T) {
	src := t.TempDir()
	out := filepath.Join(t.TempDir(), "new")
	token := strings.Repeat("b3", 32)
	raw := []byte(token)
	input := windows.DataBlob{Size: uint32(len(raw)), Data: &raw[0]}
	var protected windows.DataBlob
	if err := windows.CryptProtectData(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &protected); err != nil {
		t.Fatal(err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(protected.Data)))
	encoded := base64.StdEncoding.EncodeToString(unsafe.Slice(protected.Data, protected.Size))
	certPath := filepath.Join(src, "cert.pem")
	keyPath := filepath.Join(src, "key.pem")
	if err := CreateCertificate("receiver.test", certPath, keyPath); err != nil {
		t.Fatal(err)
	}
	type obj = map[string]any
	cfg := obj{"relay": obj{"listen": "127.0.0.1:9443", "inviteAddress": "receiver.test:9443", "forwardAddress": "forward.test:2333", "certificate": certPath, "privateKey": keyPath, "peers": []obj{{"name": "测试", "credential": obj{"encryptedToken": encoded}, "targets": []obj{{"requested": "lab.test:80", "upstream": "localhost:8080"}}}}}}
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(src, "settings.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "extra-rules.json"), []byte(`{"rules":[{"host":"lab.test","port":80,"action":"relay"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(out, src)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := os.ReadFile(certPath)
	if s.st.Running || s.st.Net.entrance() != "forward.test:2333" || len(s.st.Peers) != 1 || s.st.Peers[0].Token != token || s.st.Peers[0].Targets["lab.test:80"] != "localhost:8080" || s.st.Certificate != string(cert) || len(s.st.Rules) != 229 {
		t.Fatal("migrated profile mismatch")
	}
	s.Close()
	if duplicate, e := Open(out, src); e == nil {
		duplicate.Close()
		t.Fatal("existing data overwritten")
	}
}
