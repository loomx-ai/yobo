package execution

import (
	"context"
	"errors"
	"testing"
)

// A prompt the executor refuses outright never ran. It fails like any other
// error and must not hold the environment the way an unconfirmed stop does,
// which would pause every other Bot until someone checks the environment.
func TestRefusedPromptDoesNotHoldEnvironment(t *testing.T) {
	a := workApp(t)
	r := saveTestRoutine(t, a)
	out := controlTestRoutine(t, a, r, "run")
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		return "", errors.New("OpenCode did not accept the message: HTTP 413 Request body too large")
	}
	a.DispatchNext()
	waitWork(t, a, out.WorkItemID, "failed")
	a.wg.Wait()
	st, _ := a.store.Snapshot()
	if st.EnvironmentHold != "" {
		t.Fatal("a refused prompt held the environment", st.EnvironmentHold)
	}
}
