package app

import (
	"encoding/json"
	"testing"
)

func TestDefaultMarketIndex(t *testing.T) {
	official := "https://market.precinct.cloud/plugins/index.json"
	for in, want := range map[string]string{
		`{}`:             official,
		`{"index":""}`:   official,
		`{"index":"  "}`: official,
		`{"other":1}`:    official,
		`{"index":"https://yiyismallti.github.io/alcove-releases/plugins/index.json"}`: official,
		`{"index":" https://yiyismallti.github.io/alcove-releases/plugins/ "}`:         official,
		`{"index":"https://yiyismallti.github.io/alcove-releases/plugins"}`:            official,
		`{"index":"https://mirror.example.com/plugins/index.json"}`:                    "https://mirror.example.com/plugins/index.json",
		`{"index":"/Volumes/USB/alcove-market"}`:                                       "/Volumes/USB/alcove-market",
		`{"index":"https://yiyismallti.github.io/alcove-releases/plugins/other.json"}`: "https://yiyismallti.github.io/alcove-releases/plugins/other.json",
	} {
		var got struct {
			Index string `json:"index"`
		}
		if err := json.Unmarshal(withDefaultMarketIndex(json.RawMessage(in)), &got); err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if got.Index != want {
			t.Errorf("%s → %q, want %q", in, got.Index, want)
		}
	}
	// Other settings are kept when the address is replaced.
	var got map[string]any
	json.Unmarshal(withDefaultMarketIndex(json.RawMessage(`{"index":"https://yiyismallti.github.io/alcove-releases/plugins/index.json","other":1}`)), &got)
	if got["other"] != float64(1) {
		t.Fatalf("lost a setting: %v", got)
	}
}
