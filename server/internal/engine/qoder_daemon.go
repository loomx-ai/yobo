package engine

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// Qoder Agent SDK 1.0.59 launches qodercli --sdk and negotiates the private
// daemon protocol v2. We implement only the frames needed for a Yobo Run.
func qoderDaemonSession(ctx context.Context, client *rpc, frames <-chan object, dir, instructions, mode, observationModel string, args []string) (string, error) {
	reply, err := qoderControl(ctx, client, frames, "", "daemon.initialize", object{
		"type": "daemon.initialize", "daemon_protocol_version": 2,
		"sdk_version": "1.0.59", "capabilities": []string{"multi_session_v2"},
		"auth": object{"type": "qodercli"},
	})
	if err != nil {
		return "", err
	}
	protocol := obj(obj(reply, "response"), "response")
	if protocol["daemon_protocol_version"] != float64(2) || !qoderCapability(protocol, "multi_session_v2") {
		return "", fmt.Errorf("Qoder does not support daemon protocol v2")
	}
	reply, err = qoderControl(ctx, client, frames, "", "daemon.open_session", object{
		"type": "daemon.open_session", "cwd": dir, "worker_args": args,
	})
	if err != nil {
		return "", err
	}
	id := str(reply, "session_id")
	if id == "" {
		id = str(obj(obj(reply, "response"), "response"), "session_id")
	}
	if id == "" {
		return "", fmt.Errorf("Qoder did not return a daemon session ID")
	}
	init := object{
		"type": "initialize", "subtype": "initialize",
		"supportsCatalogReadyInitialize": true, "initializeTimeoutMs": 120000,
		"independentPlanModeControls": true,
	}
	if instructions != "" {
		init["appendSystemPrompt"] = instructions
	}
	if mode != "" {
		init["permissionMode"] = mode
	}
	reply, err = qoderControl(ctx, client, frames, id, "initialize", init)
	if err != nil {
		return "", err
	}
	ready := obj(obj(reply, "response"), "response")
	if !qoderCapability(ready, "msg_lifecycle_v1") {
		return "", fmt.Errorf("Qoder did not advertise streaming input receipts")
	}
	if observationModel != "" && !slices.ContainsFunc(array(ready, "models"), func(value any) bool {
		model, _ := value.(map[string]any)
		return model["isEnabled"] == true && (str(model, "value") == observationModel || str(model, "modelId") == observationModel)
	}) {
		return "", errQoderObservationUnsupported
	}
	return id, nil
}

func qoderCapability(payload object, name string) bool {
	for _, capability := range array(payload, "capabilities") {
		if capability == name {
			return true
		}
	}
	return false
}

func qoderScoped(frame object, session string) object {
	if session != "" {
		frame["session_id"] = session
	}
	return frame
}

func qoderDaemonFailed(p object, session string) bool {
	if session == "" {
		return false
	}
	if str(p, "type") == "protocol_error" {
		return true
	}
	return str(p, "type") == "status_event" && str(p, "status") == "daemon.session_updated" &&
		str(obj(p, "data"), "local_session_id") == session && str(obj(p, "data"), "state") == "failed"
}

func qoderRequest(session, id string, request object) object {
	return qoderScoped(object{"type": "control_request", "request_id": id, "request": request}, session)
}

func qoderControl(ctx context.Context, client *rpc, frames <-chan object, session, id string, request object) (object, error) {
	if err := client.send(ctx, qoderRequest(session, id, request)); err != nil {
		return nil, err
	}
	for {
		select {
		case p := <-frames:
			if qoderDaemonFailed(p, session) {
				return nil, fmt.Errorf("Qoder daemon failed during %s", id)
			}
			response := obj(p, "response")
			switch str(p, "type") {
			case "control_response":
				if str(response, "request_id") != id || (session != "" && str(p, "session_id") != session) {
					continue
				}
				if str(response, "subtype") == "success" {
					return p, nil
				}
				detail := str(response, "error")
				if str(request, "type") != "" {
					// SDK errors may include the worker arguments, including
					// the credentials for the private MCP endpoint.
					detail = str(response, "code")
					if detail == "" {
						detail = "request rejected"
					}
				}
				return nil, fmt.Errorf("Qoder %s failed: %s", id, detail)
			case "control_request":
				if session != "" && str(p, "session_id") != session {
					continue
				}
				_ = client.Send(qoderScoped(object{"type": "control_response", "response": object{
					"subtype": "error", "request_id": str(p, "request_id"), "error": "Unsupported Qoder control request.",
				}}, session))
			case "protocol_error":
				return nil, fmt.Errorf("Qoder rejected the daemon protocol")
			}
		case <-ctx.Done():
			return nil, fmt.Errorf("Qoder %s: %w", id, ctx.Err())
		case <-client.ended:
			if str(request, "type") != "" {
				return nil, fmt.Errorf("Qoder daemon exited during %s", id)
			}
			return nil, fmt.Errorf("Qoder exited during initialization: %s", client.stderr.String())
		}
	}
}

func qoderShutdown(client *rpc, frames <-chan object) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = qoderControl(ctx, client, frames, "", "daemon.shutdown", object{"type": "daemon.shutdown"})
	select {
	case <-client.ended:
	case <-ctx.Done():
	}
}
