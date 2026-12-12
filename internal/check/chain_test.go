package check

import (
	"strings"
	"testing"
)

func TestCheckChainTopology(t *testing.T) {
	const valid = `{"type":"meta","version":2}
{"type":"task","state":"NEXT","id":"00000001","title":"Wash","chain":{"next_id":"00000002","delay_days":0,"active":true}}
{"type":"task","state":"TODO","id":"00000002","title":"Dry","tags":["defer"],"chain":{"next_id":"00000001","delay_days":1,"active":false}}
`
	if check := CheckText([]byte(valid)); !check.OK() || len(check.Warnings) != 0 {
		t.Fatalf("valid cycle: %+v", check)
	}
	for name, bad := range map[string]string{
		"dangling":          strings.Replace(valid, `"next_id":"00000002"`, `"next_id":"00000009"`, 1),
		"self":              strings.Replace(valid, `"next_id":"00000002"`, `"next_id":"00000001"`, 1),
		"missing hold":      strings.Replace(valid, `"tags":["defer"],`, "", 1),
		"two current":       strings.NewReplacer(`"tags":["defer"],`, "", `"active":false`, `"active":true`).Replace(valid),
		"no current":        strings.NewReplacer(`"title":"Wash"`, `"title":"Wash","tags":["defer"]`, `"active":true`, `"active":false`).Replace(valid),
		"missing flag":      strings.Replace(valid, `,"active":false`, "", 1),
		"future step dated": strings.Replace(valid, `"tags":["defer"]`, `"tags":["defer"],"scheduled":"2026-01-01"`, 1),
		"null delay":        strings.Replace(valid, `"delay_days":1`, `"delay_days":null`, 1),
		"tail":              valid + `{"type":"task","state":"TODO","id":"00000003","title":"Fold","tags":["defer"],"chain":{"next_id":"00000001","delay_days":1,"active":false}}` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			if check := CheckText([]byte(bad)); check.OK() {
				t.Fatal("accepted invalid chain")
			}
		})
	}
}
