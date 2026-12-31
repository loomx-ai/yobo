package enginetest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func init() {
	name, fixture := strings.CutPrefix(filepath.Base(os.Args[0]), "yobo-fixture-")
	if !fixture {
		return
	}
	engine := strings.TrimSuffix(name, ".exe")
	args := os.Args[1:]
	first := ""
	if len(args) > 0 {
		first = args[0]
	}
	switch first {
	case "--version":
		if engine == "opencode" {
			fmt.Println("opencode v2.4.2")
		} else {
			fmt.Println("test")
		}
		os.Exit(0)
	case "login":
		os.Exit(0)
	case "auth":
		if engine == "devin" && strings.Join(args, " ") == "auth status" {
			fmt.Println("Logged in")
			os.Exit(0)
		}
		if (engine == "mimo" || engine == "kilo") && strings.Join(args, " ") == "auth list --pure" {
			fmt.Println("1 credential")
			os.Exit(0)
		}
	case "status":
		fmt.Println(`{"logged_in":true}`)
		os.Exit(0)
	case "--cli":
		if engine == "claude" && strings.Join(args, " ") == "--cli auth status --json" {
			fmt.Println(`{"loggedIn":true}`)
			os.Exit(0)
		}
	case "acp":
		if len(args) > 1 && args[1] == "--help" {
			fmt.Println("--process-per-session")
			os.Exit(0)
		}
	}
	log := filepath.Join(filepath.Dir(os.Args[0]), "rpc.log")
	record := func(suffix string) {
		if err := os.WriteFile(log+suffix, []byte(strings.Join(args, "\n")+"\n"), 0600); err != nil {
			os.Exit(2)
		}
	}
	os.Args = []string{os.Args[0], "--", log}
	switch {
	case engine == "codex":
		record(".args")
		os.Setenv("YOBO_FAKE_CODEX", "1")
	case engine == "opencode":
		os.Args = append(os.Args, args...)
		os.Setenv("YOBO_FAKE_OPENCODE", "1")
	case engine == "deepseek" && len(args) > 1 && args[1] == "web":
		record(".web.args")
		os.Setenv("YOBO_FAKE_WEB", "1")
	case engine == "qoder" && first != "--acp":
		record(".sdk.args")
		os.Args[2] = log + ".sdk"
		os.Setenv("YOBO_FAKE_QODER_SDK", "1")
		os.Setenv("YOBO_FAKE_QODER_TRANSPORT", args[0])
	default:
		record(".acp.args")
		os.Args = []string{os.Args[0], "--", engine, log}
		os.Setenv("YOBO_FAKE_ACP", "1")
	}
	Run()
	os.Exit(0)
}
