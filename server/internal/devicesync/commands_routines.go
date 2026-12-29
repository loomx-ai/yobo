package devicesync

import (
	"slices"

	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

func RoutineActions() []string { return []string{"pause", "pause_stop", "resume", "run"} }

func (h *Host) prepareRoutineControl(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args routines.RoutineControlInput
	if !input.decodePayload(&args) || !slices.Contains(RoutineActions(), args.Action) {
		return nil
	}
	op.payload = args
	var routine *routines.Routine
	op.authorize = func(st *state.State, d state.SyncDevice) (string, error) {
		var err error
		routine, err = scopedRoutine(st, d, input.Target)
		if err != nil {
			return "", err
		}
		return routine.BotID, nil
	}
	op.validate = func(*state.State) error {
		if args.ExpectedVersion != routine.StateVersion {
			return state.ErrSyncConflict
		}
		return nil
	}
	op.visibleConflict = func(*state.State, state.SyncDevice) any {
		return map[string]any{"name": routine.Name, "enabled": routine.Enabled, "stateVersion": routine.StateVersion}
	}
	op.apply = func(guard state.SyncTransaction) error {
		args.RequestID = digest([]byte(input.Epoch + input.key))
		_, err := h.exec.ControlSyncedRoutine(input.Target, args, guard)
		return err
	}
	return op
}

type routinePatchInput struct {
	Name                        *string `json:"name,omitempty"`
	Instructions                *string `json:"instructions,omitempty"`
	ExpectedNameRevision        int     `json:"expectedNameRevision,omitempty"`
	ExpectedInstructionRevision int     `json:"expectedInstructionRevision,omitempty"`
}

func (h *Host) prepareRoutinePatch(input commandRequest) *preparedCommand {
	op := &preparedCommand{}
	var args routinePatchInput
	if !input.decodePayload(&args) || args.Name != nil && args.ExpectedNameRevision <= 0 ||
		args.Instructions != nil && args.ExpectedInstructionRevision <= 0 {
		return nil
	}
	op.payload = args
	var routine *routines.Routine
	op.authorize = func(st *state.State, d state.SyncDevice) (string, error) {
		var err error
		routine, err = scopedRoutine(st, d, input.Target)
		if err != nil {
			return "", err
		}
		return routine.BotID, nil
	}
	op.validate = func(*state.State) error {
		current := visibleRoutineConfig(routine)
		if args.Name != nil && args.ExpectedNameRevision != current.NameRevision ||
			args.Instructions != nil && args.ExpectedInstructionRevision != current.InstructionRevision {
			return state.ErrSyncConflict
		}
		return nil
	}
	op.visibleConflict = func(*state.State, state.SyncDevice) any { return visibleRoutineConfig(routine) }
	op.apply = func(guard state.SyncTransaction) error {
		return h.exec.PatchSyncedRoutine(input.Target, args.Name, args.Instructions, guard)
	}
	return op
}
