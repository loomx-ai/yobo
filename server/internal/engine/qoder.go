package engine

import (
	"context"
	"errors"
	"time"
)

func (a *Host) acpModels(ctx context.Context, engine string, info RuntimeInfo) (options []ModelOption, resultErr error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	s, release, err := a.acquireACP(ctx, engine, info)
	if err != nil {
		return nil, err
	}
	defer release()
	// Like execution setup, retain the session ID when the caller cancels so
	// cleanup can close it without retiring the shared process unnecessarily.
	setupParent := a.ctx
	if s.isolated {
		setupParent = ctx
	}
	setupCtx, setupCancel := context.WithTimeout(setupParent, 45*time.Second)
	defer setupCancel()
	result, err := s.newSession(setupCtx, s.dir, []any{})
	if err != nil {
		return nil, err
	}
	sid := str(result, "sessionId")
	s.mu.Lock()
	s.sessions[sid] = &acpSession{ctx: ctx, configOptions: array(result, "configOptions")}
	s.mu.Unlock()
	defer func() {
		if err := s.closeSession(a.ctx, sid); resultErr == nil {
			resultErr = err
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if engine == "antigravity" {
		return s.antigravityModels(ctx, sid, result)
	}
	if _, ok := externalAgents[engine]; ok {
		return externalModels(result), nil
	}
	options = []ModelOption{}
	seen := map[string]bool{}
	for _, value := range array(obj(result, "models"), "availableModels") {
		row, ok := value.(map[string]any)
		if !ok || str(row, "modelId") == "" || seen[str(row, "modelId")] {
			continue
		}
		id, label := str(row, "modelId"), str(row, "name")
		if label == "" {
			label = id
		}
		seen[id] = true
		option := ModelOption{ID: id, Label: label, IsDefault: id == str(obj(result, "models"), "currentModelId")}
		if err := s.setModel(ctx, sid, id, result); err != nil {
			return nil, err
		}
		config := s.qoderReasoning(sid)
		for _, value := range array(config, "options") {
			choice, _ := value.(map[string]any)
			if effort := str(choice, "value"); effort != "" {
				option.ReasoningEfforts = append(option.ReasoningEfforts, ReasoningOption{Effort: effort, Description: str(choice, "name")})
			}
		}
		option.DefaultReasoningEffort = str(config, "currentValue")
		options = append(options, option)
	}
	return options, nil
}

// Qoder publishes model-specific capabilities in config_option_update before
// replying to session/set_model; keep them scoped to that native session.
func (s *acpServer) qoderReasoning(sid string) object {
	s.mu.Lock()
	session := s.sessions[sid]
	s.mu.Unlock()
	if session == nil {
		return nil
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	for _, value := range session.configOptions {
		option, _ := value.(map[string]any)
		if str(option, "id") == "reasoning_effort" && str(option, "type") == "select" {
			return option
		}
	}
	return nil
}

func (s *acpServer) setQoderEffort(ctx context.Context, sid, effort string) error {
	allowed := false
	for _, value := range array(s.qoderReasoning(sid), "options") {
		choice, _ := value.(map[string]any)
		if str(choice, "value") == effort {
			allowed = true
			break
		}
	}
	if !allowed {
		return errors.New("This Qoder model does not support the selected reasoning effort. Select another option.")
	}
	raw, err := s.client.Call(ctx, "session/set_config_option", object{"sessionId": sid, "configId": "reasoning_effort", "value": effort})
	if err != nil {
		return err
	}
	for _, value := range array(decode(raw), "configOptions") {
		option, _ := value.(map[string]any)
		if str(option, "id") == "reasoning_effort" && str(option, "currentValue") == effort {
			return nil
		}
	}
	return errors.New("Qoder did not confirm the selected reasoning effort. Execution has not started.")
}
