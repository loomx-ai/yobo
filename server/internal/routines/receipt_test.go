package routines

import (
	"strings"
	"testing"
)

func TestReceiptWithoutWorkdirRemovesMultilineDirectory(t *testing.T) {
	routine := Routine{
		Name:    "Review reports",
		Workdir: "/private/yobo\nsecond-line-with-private-data",
		NextAt:  "2026-11-24T09:00:00Z",
		Enabled: true,
		Schedule: RoutineSchedule{
			Kind: "interval", EveryMinutes: 60, TimeZone: "UTC",
		},
	}
	for _, language := range []string{"en", "zh-CN", "zh-TW"} {
		t.Run(language, func(t *testing.T) {
			local := routine.Receipt(language)
			remote := ReceiptWithoutWorkdir(local)
			if !strings.Contains(local, routine.Workdir) || strings.Contains(remote, "/private/yobo") || strings.Contains(remote, "second-line-with-private-data") {
				t.Fatalf("unexpected local or remote routine receipt: %q / %q", local, remote)
			}
			if !strings.Contains(remote, routine.Name) || !strings.Contains(remote, routine.NextAt) {
				t.Fatalf("remote receipt lost the routine name or next run: %q", remote)
			}
			run := routine.RunReceipt(language)
			if ReceiptWithoutWorkdir(run) != run {
				t.Fatalf("run receipt changed: %q", run)
			}
		})
	}
}
