package httpapi

import (
	"context"
	"io"

	"yobo/server/internal/app/assistant"
	"yobo/server/internal/app/botconfig"
	"yobo/server/internal/app/connections"
	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/app/eventtasks"
	"yobo/server/internal/chat"
	"yobo/server/internal/devicesync"
	"yobo/server/internal/engine"
	"yobo/server/internal/routines"
	"yobo/server/internal/settings"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

type object = map[string]any

type API struct {
	Devices       *devicesync.Host
	Assistant     *assistant.Service
	AssistantSync *assistant.Coordinator
	context       context.Context
	store         *state.Store
	bots          *botconfig.Commands
	execution     Commands
	eventTasks    *eventtasks.Scheduler
	connections   *connections.Service
	dingTalk      *dingtalkchannel.Service
}

func New(ctx context.Context, store *state.Store, exec Commands, events *eventtasks.Scheduler, bots *botconfig.Commands, connections *connections.Service, channel *dingtalkchannel.Service) *API {
	return &API{context: ctx, store: store, execution: exec, eventTasks: events, bots: bots, connections: connections, dingTalk: channel}
}

type snapshotReader interface {
	CaptureStateView() (state.State, int64, map[string]string, map[string]chat.StreamPosition, []string, map[string][]chat.ProgressStep)
	CaptureLiveView() (state.State, int64, map[string]string, map[string]chat.StreamPosition, []string, map[string][]chat.ProgressStep)
	RuntimeInfos() []engine.RuntimeInfo
}

type Commands interface {
	snapshotReader
	CaptureState() (state.State, int64, map[string]string, map[string]chat.StreamPosition, []string, map[string][]chat.ProgressStep)

	Models(context.Context, string) ([]engine.ModelOption, error)
	SaveSettings(settings.Settings) error
	PrepareRuntime(string) error
	CancelRuntimeInstall(string)
	LoginAgent(context.Context, string, engine.LoginOptions) error
	DetectRuntimes()
	SetRuntimeKey(string)

	SendMessage(string, chat.SendMessageInput) (state.Run, error)
	IntroduceBot(string) (chat.Conversation, error)
	MarkMessagesRead(string, chat.MarkMessagesReadInput) error
	Summarize(string) error
	Cancel(string) error
	StopConversation(string, state.StopConversationInput, *state.SyncTransaction) error
	Resolve(string, string, string) error

	SelectPendingQuestion(string) error
	SelectQuestion(string, string) error
	ControlRoutine(string, routines.RoutineControlInput) (routines.RoutineCommandResult, error)
	ConfigureMigratedRoutineDirectory(string, routines.MigratedRoutineDirectoryInput) error
	CancelWork(string) error
	ContinueWork(string, work.Input, bool) (state.Run, error)
	ClearEnvironmentHold(bool, string) error

	AttachFile(string, string, io.Reader) (workspace.File, error)
	File(string) (state.StoredFile, error)
}
