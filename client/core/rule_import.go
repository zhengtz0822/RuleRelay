package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

const maxRuleImportBytes = 4 << 20

func loadRuleImport(path string) ([]rule, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, maxRuleImportBytes+1))
	if err != nil {
		return nil, err
	}
	if len(content) > maxRuleImportBytes {
		return nil, errors.New("rule file exceeds 4 MiB")
	}
	return parseRuleImport(content)
}

func parseRuleImport(content []byte) ([]rule, error) {
	content = bytes.TrimSpace(bytes.TrimPrefix(content, []byte{0xef, 0xbb, 0xbf}))
	if len(content) == 0 {
		return nil, errors.New("rule file is empty")
	}
	var entries []json.RawMessage
	switch content[0] {
	case '[':
		if err := json.Unmarshal(content, &entries); err != nil {
			return nil, err
		}
	case '{':
		var profile struct {
			Rules []json.RawMessage `json:"rules"`
		}
		if err := json.Unmarshal(content, &profile); err != nil {
			return nil, err
		}
		entries = profile.Rules
	default:
		return nil, errors.New(`expected a rule array or a JSON object with a "rules" array`)
	}
	if len(entries) == 0 {
		return nil, errors.New(`expected at least one rule in the "rules" array`)
	}
	rules := make([]rule, len(entries))
	for index, data := range entries {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&rules[index]); err != nil {
			return nil, fmt.Errorf("rule %d: %w", index+1, err)
		}
		normalized, err := normalizeRule(rules[index])
		if err != nil {
			return nil, fmt.Errorf("rule %d: %w", index+1, err)
		}
		rules[index] = normalized
	}
	return rules, nil
}
