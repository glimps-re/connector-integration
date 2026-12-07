package sdk

import (
	"encoding/json"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestConnectorManagerClientConfig_encodesWithACallback(t *testing.T) {
	conf := ConnectorManagerClientConfig{URL: "https://console", APIKey: "key", OnKeyRefused: func(bool) {}}
	tests := []struct {
		name   string
		encode func(any) ([]byte, error)
		decode func([]byte, any) error
	}{
		{"json", json.Marshal, json.Unmarshal},
		{"yaml", yaml.Marshal, yaml.Unmarshal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := tt.encode(conf)
			if err != nil {
				t.Fatal(err)
			}
			var got ConnectorManagerClientConfig
			if err := tt.decode(raw, &got); err != nil {
				t.Fatal(err)
			}
			if got.URL != conf.URL || got.APIKey != conf.APIKey || got.OnKeyRefused != nil {
				t.Fatalf("decoded %+v from %s", got, raw)
			}
		})
	}
}
