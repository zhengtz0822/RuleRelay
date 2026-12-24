package defaults

import (
	_ "embed"
	"encoding/json"
	"rule-relay/internal/wire"
)

//go:embed BuiltInRules.json
var data []byte

func Rules() []wire.Rule {
	var r []wire.Rule
	if json.Unmarshal(data, &r) != nil || wire.Validate(r) != nil {
		panic("invalid embedded policy")
	}
	return r
}
