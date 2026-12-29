package execution_test

import (
	"os"
	"testing"
	"yobo/server/internal/app"
	"yobo/server/internal/app/execution"
)

func TestMain(m *testing.M) {
	execution.OpenStore = app.OpenStore
	execution.OpenTestApp = func(dir, workdir string, key <-chan string) (*execution.Service, func(), error) {
		system, err := app.New(dir, workdir, key)
		if err != nil {
			return nil, nil, err
		}
		return system.Execution, system.Close, nil
	}
	os.Exit(m.Run())
}
