package plugin

import (
	"context"
	"encoding/json"
	"testing"
)

// With no legacy plugins, List is [] on the wire. Before it was null, and the
// Extensions → Installed page showed "Cannot read properties of null (reading
// 'length')" on every install without plugins.
func TestListEmptyIsArray(t *testing.T) {
	s := newStore(t)
	got, err := s.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got)
	if string(raw) != "[]" {
		t.Fatalf("empty list = %s", raw)
	}
}
