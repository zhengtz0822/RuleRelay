package receiver

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"rule-relay/internal/wire"
)

func (st *state) migrate(dir string) error {
	var old struct {
		Relay struct {
			Listen, InviteAddress, ForwardAddress, Certificate, PrivateKey string
			Peers                                                          []struct {
				Name       string
				Credential struct{ EncryptedToken string }
				Targets    []struct{ Requested, Upstream string }
			}
		}
	}
	if err := readLegacyJSON(filepath.Join(dir, "settings.json"), &old); err != nil {
		return err
	}
	r := old.Relay
	st.Net = Network{Listen: r.Listen, Address: r.InviteAddress, Forward: r.ForwardAddress}
	if r.Certificate != "" || r.PrivateKey != "" {
		cert, err := os.ReadFile(wire.RelativeTo(filepath.Join(dir, "settings.json"), r.Certificate))
		if err != nil {
			return err
		}
		key, err := os.ReadFile(wire.RelativeTo(filepath.Join(dir, "settings.json"), r.PrivateKey))
		if err != nil {
			return err
		}
		st.Certificate = string(cert)
		st.Key = string(key)
		st.Custom = true
	}
	for _, p := range r.Peers {
		st.NextID++
		u := peer{PeerView: PeerView{ID: st.NextID, Name: p.Name, Enabled: true, Targets: map[string]string{}}, Token: randomHex(32)}
		if p.Credential.EncryptedToken != "" {
			token, err := unseal(p.Credential.EncryptedToken)
			if err != nil {
				return err
			}
			u.Token = token
		}
		for _, m := range p.Targets {
			if _, ok := u.Targets[m.Requested]; ok {
				return errors.New("旧配置存在重复映射")
			}
			u.Targets[m.Requested] = m.Upstream
		}
		st.Peers = append(st.Peers, u)
	}
	path := filepath.Join(dir, "extra-rules.json")
	var rules []wire.Rule
	if err := readLegacyJSON(path, &rules); err != nil && !os.IsNotExist(err) {
		var extra struct{ Rules []wire.Rule }
		if e := readLegacyJSON(path, &extra); e != nil || extra.Rules == nil {
			return err
		}
		rules = extra.Rules
	}
	st.Rules = append(st.Rules, rules...)
	return nil
}
func readLegacyJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(b) >= 3 && string(b[:3]) == "\xef\xbb\xbf" {
		b = b[3:]
	}
	return json.Unmarshal(b, v)
}
