package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
)

// relayMCP runs in a short-lived child started by the CLI. It never opens
// the desktop profile or follows redirects with the session credential.
func relayMCP(input io.Reader, output io.Writer, port, key string) error {
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 || key == "" {
		return errors.New("Missing local tool session")
	}
	endpoint := "http://127.0.0.1:" + port + "/mcp"
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	lines := bufio.NewScanner(input)
	lines.Buffer(make([]byte, 4096), 2<<20)
	encoder := json.NewEncoder(output)
	for lines.Scan() {
		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(lines.Bytes()))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return err
		}
		if res.StatusCode == http.StatusAccepted {
			res.Body.Close()
			continue
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			return errors.New("Local tool session unavailable")
		}
		var reply json.RawMessage
		err = json.NewDecoder(res.Body).Decode(&reply)
		res.Body.Close()
		if err != nil {
			return err
		}
		if err := encoder.Encode(reply); err != nil {
			return err
		}
	}
	return lines.Err()
}
