package config

import (
	"os"
	"strings"
	"testing"
)

func TestExampleRequiresExternalKey(t *testing.T) {
	for _, path := range []string{"../../docker/stack-evocrm.yml", "../../docker/examples/docker-compose.yml", "../../docker/examples/docker-compose.full.yml", "../../docker/examples/docker-compose.swarm.yml"} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "$"+"{GLOBAL_API_KEY:?") {
			t.Errorf("%s must require an external key", path)
		}
	}
}

func TestGlobalKeyValidation(t *testing.T) {
	for _, s := range []string{"", "  ", " padded "} {
		if validGlobalAPIKey(s) {
			t.Error("accepted a missing or malformed key")
		}
	}
	if !validGlobalAPIKey(strings.Repeat("x", 40)) {
		t.Error("rejected a synthetic key")
	}
}
