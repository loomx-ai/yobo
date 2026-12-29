package execution

import (
	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/engine"
	"yobo/server/internal/routines"
	"yobo/server/internal/settings"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

type (
	Approval             = state.Approval
	Bot                  = bots.Bot
	BotMention           = chat.BotMention
	Conversation         = chat.Conversation
	Delivery             = work.Delivery
	File                 = workspace.File
	Message              = chat.Message
	MessageQuote         = chat.MessageQuote
	Question             = chat.Question
	Routine              = routines.Routine
	RoutineCommandResult = routines.RoutineCommandResult
	RoutineControlInput  = routines.RoutineControlInput
	RoutineSchedule      = routines.RoutineSchedule
	Run                  = state.Run
	RuntimeInfo          = engine.RuntimeInfo
	SaveRoutineInput     = routines.SaveRoutineInput
	SendMessageInput     = chat.SendMessageInput
	Settings             = settings.Settings
	State                = state.State
	Store                = state.Store
	StoredFile           = state.StoredFile
	ToolSpec             = engine.ToolSpec
	VersionConflict      = routines.VersionConflict
	WorkInput            = work.Input
	WorkItem             = work.WorkItem
	WorkReport           = work.WorkReport

	engineInput = engine.Input
)

func ID() string  { return state.ID() }
func now() string { return state.Now() }
