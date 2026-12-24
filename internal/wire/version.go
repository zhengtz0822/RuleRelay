package wire

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const RulesPath = "/v1/rules"
const MaxRulesSize = 4 << 20

type Snapshot struct {
	Version string `json:"version"`
	Rules   []Rule `json:"rules"`
}

func Version(rules []Rule) string {
	// Field order is part of the v1 desktop invitation format.
	b, _ := json.Marshal(struct {
		Rules   []Rule `json:"rules"`
		Default Action `json:"defaultAction"`
	}{rules, Direct})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func Validate(rules []Rule) error {
	if len(rules) == 0 || len(rules) > 10000 {
		return errors.New("规则数应为 1 到 10000")
	}
	for i, r := range rules {
		r.Host = strings.TrimSpace(r.Host)
		normalized, err := NormalizeRule(r)
		if err != nil {
			return fmt.Errorf("第 %d 条规则无效，%w", i+1, err)
		}
		rules[i] = normalized
	}
	return nil
}
