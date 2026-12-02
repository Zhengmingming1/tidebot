package ipc

import (
	"context"
	"encoding/json"
	"testing"
)

func TestEmptyList(t *testing.T) {
	var nilStrs []string
	var nilMaps []map[string]any
	var nilBytes []byte
	var nilRaw json.RawMessage
	var nilMap map[string]int
	type row struct{ A int }
	var nilRows []row
	cases := []struct {
		in   any
		want string
	}{
		{nilStrs, "[]"},
		{nilMaps, "[]"},
		{nilRows, "[]"},
		{[]string{"a"}, `["a"]`},
		{nil, "null"},
		{nilBytes, "null"},
		{nilRaw, "null"},
		{nilMap, "null"},
		{map[string]any{"rows": nilStrs}, `{"rows":null}`}, // only the top level
		{3, "3"},
	}
	for i, c := range cases {
		b, err := json.Marshal(EmptyList(c.in))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != c.want {
			t.Fatalf("case %d: %s, want %s", i, b, c.want)
		}
	}
}

// A list method with nothing in it answers [] on the wire (was null).
func TestDispatchNilSliceIsEmptyArray(t *testing.T) {
	srv := NewServer(nil)
	srv.Register("rows.list", func(context.Context, json.RawMessage) (any, error) {
		var out []struct{ ID string }
		return out, nil
	})
	srv.Register("rows.delete", func(context.Context, json.RawMessage) (any, error) { return nil, nil })
	if got := string(srv.dispatch(context.Background(), Request{Method: "rows.list"}).Result); got != "[]" {
		t.Fatalf("rows.list = %s", got)
	}
	if got := string(srv.dispatch(context.Background(), Request{Method: "rows.delete"}).Result); got != "null" {
		t.Fatalf("rows.delete = %s", got)
	}
	if m := srv.Methods(); len(m) != 2 || m[0] != "rows.delete" || m[1] != "rows.list" {
		t.Fatalf("methods %v", m)
	}
}
