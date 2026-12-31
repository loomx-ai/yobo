package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"yobo/server/internal/app"
	"yobo/server/internal/devicesync"
	"yobo/server/internal/state"
	"yobo/server/internal/telemetry"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--mcp-stdio" {
		if err := relayMCP(os.Stdin, os.Stdout, os.Getenv("YOBO_MCP_PORT"), os.Getenv("YOBO_MCP_TOKEN")); err != nil {
			log.Fatal(err)
		}
		return
	}
	dir := flag.String("data-dir", os.Getenv("YOBO_DATA_DIR"), "user data directory (overrides automatic selection)")
	legacy := flag.String("legacy-data-dir", "", "previous Yobo profile directory")
	static := flag.String("static", "", "built UI directory")
	port := flag.String("port", "0", "loopback port")
	dev := flag.String("dev-origin", "", "development UI origin")
	desktopStdin := flag.Bool("desktop-stdin", false, "read the desktop credential frame and stop when the desktop closes stdin")
	keyStdin := flag.Bool("deepseek-key-stdin", false, "restore the desktop DeepSeek API key through stdin")
	syncListen := flag.String("sync-listen", os.Getenv("YOBO_SYNC_LISTEN"), "HTTPS address for device sync")
	syncCert := flag.String("sync-cert", os.Getenv("YOBO_SYNC_CERT"), "TLS certificate chain for device sync")
	syncKey := flag.String("sync-key", os.Getenv("YOBO_SYNC_KEY"), "TLS key for device sync")
	syncURL := flag.String("sync-url", os.Getenv("YOBO_SYNC_URL"), "HTTPS origin advertised for local-network pairing")
	announce := flag.String("announce", "", "write the local client connection as a private JSON file")
	backgroundPlan := flag.String("check-background-host", "", "check Harness availability in this login session and exit")
	restore := flag.String("restore-from", "", "restore a SQLite backup before starting the local service")
	flag.Parse()
	if *dir == "" {
		home, e := os.UserHomeDir()
		if e != nil {
			log.Fatal(e)
		}
		if *legacy == "" {
			base, e := os.UserConfigDir()
			if e != nil {
				log.Fatal(e)
			}
			*legacy = filepath.Join(base, "Yobo")
		}
		*dir, e = defaultDataDir(filepath.Join(home, ".yobo"), *legacy)
		if e != nil {
			log.Fatal(e)
		}
	}
	if *backgroundPlan != "" {
		if err := checkBackgroundHost(*dir, *backgroundPlan, *announce); err != nil {
			log.Fatal(err)
		}
		return
	}
	if e := os.MkdirAll(*dir, 0700); e != nil {
		log.Fatal(e)
	}
	if *restore != "" {
		if err := state.RestoreDatabase(*dir, *restore); err != nil {
			log.Fatal(err)
		}
	}
	var desktopKey <-chan string
	var desktopClosed <-chan struct{}
	if *desktopStdin {
		// A desktop that exits also closes the service's stdout and stderr pipes.
		// Let writes fail so the service can release its data directory normally.
		brokenPipe := make(chan os.Signal, 1)
		signal.Notify(brokenPipe, syscall.SIGPIPE)
		defer signal.Stop(brokenPipe)
		desktopKey, desktopClosed = readDesktopInput(os.Stdin)
	} else if *keyStdin {
		key := make(chan string, 1)
		desktopKey = key
		go func() {
			defer close(key)
			if raw, err := io.ReadAll(io.LimitReader(os.Stdin, 513)); err == nil && len(raw) <= 512 {
				key <- strings.TrimSpace(string(raw))
			}
		}()
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(stop)
	app, e := app.New(*dir, "", desktopKey)
	if e != nil {
		log.Fatal(e)
	}
	defer app.Close()
	defer app.Devices.StopLAN()
	var syncServer *http.Server
	if *syncListen != "" {
		if !devicesync.ValidLANURL(*syncURL) {
			log.Fatal("Device sync requires an HTTPS sync-url with the TLS certificate's hostname")
		}
		app.Devices.SetLANURL(*syncURL)
		ln, err := net.Listen("tcp", *syncListen)
		if err != nil {
			log.Fatal(err)
		}
		syncServer, err = devicesync.ServeTLS(ln, app.Devices, *syncCert, *syncKey)
		if err != nil {
			_ = ln.Close()
			log.Fatal(err)
		}
	}
	if *syncListen == "" {
		if err := app.Devices.StartLAN(); err != nil {
			log.Print("Could not restore the previous LAN listener. Yobo will retry when LAN sync is enabled.")
		}
	}
	app.StartDeviceGroup()
	listener, e := net.Listen("tcp", "127.0.0.1:"+*port)
	if e != nil {
		log.Fatal(e)
	}
	token := os.Getenv("YOBO_TOKEN")
	if token == "" {
		token = state.ID() + state.ID()
	}
	server := &http.Server{Handler: app.Handler(token, listener.Addr().String(), *dev, *static), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 90 * time.Second}
	connection := map[string]any{"url": "http://" + listener.Addr().String(), "token": token, "pid": os.Getpid()}
	if *desktopStdin || *announce != "" {
		var stopStatistics func()
		server.Handler, stopStatistics = telemetry.Attach(server.Handler, *dir, state.ID()+state.ID(), connection, app.ReportReadiness)
		defer stopStatistics()
	}
	if *announce != "" {
		binary, err := os.Executable()
		if err != nil {
			log.Fatal(err)
		}
		image, err := os.ReadFile(binary)
		if err != nil {
			log.Fatal(err)
		}
		connection["serverSha256"] = fmt.Sprintf("%x", sha256.Sum256(image))
		if err := announceService(*announce, connection); err != nil {
			log.Fatal(err)
		}
		defer os.Remove(*announce)
	}
	if !*desktopStdin {
		delete(connection, "statistics")
	}
	if err := json.NewEncoder(os.Stdout).Encode(connection); err != nil && *desktopStdin {
		_ = listener.Close()
		return
	}
	go func() {
		if e := server.Serve(listener); e != nil && e != http.ErrServerClosed {
			log.Print(e)
		}
	}()
	select {
	case <-stop:
	case <-desktopClosed:
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if syncServer != nil {
		_ = syncServer.Shutdown(ctx)
		_ = syncServer.Close()
	}
	server.Shutdown(ctx)
}

// The first line carries a JSON string. The pipe stays open for as long as
// Electron owns the foreground host. Credentials are delivered independently.
func readDesktopInput(input io.Reader) (<-chan string, <-chan struct{}) {
	key := make(chan string, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		reader := bufio.NewReaderSize(input, 4096)
		line, err := reader.ReadSlice('\n')
		var value string
		if err == nil && json.Unmarshal(line, &value) == nil && len(value) <= 512 {
			key <- strings.TrimSpace(value)
		}
		close(key)
		if err == nil || errors.Is(err, bufio.ErrBufferFull) {
			_, _ = io.Copy(io.Discard, reader)
		}
	}()
	return key, done
}
