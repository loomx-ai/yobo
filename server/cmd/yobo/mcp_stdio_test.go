package main

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStdioMCPRelay(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		calls++
		if calls == 2 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		fmt.Fprintf(w, "{\n\"id\":%d, \"result\":{}\n}", calls)
	}))
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	in := `{"id":1,"method":"initialize"}
{"method":"notifications/initialized"}
{"id":3,"method":"tools/list"}
`
	if err := relayMCP(strings.NewReader(in), &out, port, "secret"); err != nil {
		t.Fatal(err)
	}
	if out.String() != "{\"id\":1,\"result\":{}}\n{\"id\":3,\"result\":{}}\n" {
		t.Fatal(out.String())
	}
	for _, invalid := range []string{"", "0", "65536", "80@example.com"} {
		if relayMCP(strings.NewReader(""), &out, invalid, "secret") == nil {
			t.Fatal("invalid port accepted", invalid)
		}
	}
	if relayMCP(strings.NewReader(in), &out, port, "wrong") == nil {
		t.Fatal("rejected session treated as successful")
	}
}
