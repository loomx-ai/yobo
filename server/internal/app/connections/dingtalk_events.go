package connections

import (
	"context"
	"errors"

	dingevents "yobo/server/internal/eventapps/dingtalk"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

func (c *Service) DingTalkRuntime(ctx context.Context, login bool) (dingevents.Runtime, error) {
	if c.dingTalkEvents == nil {
		return dingevents.Runtime{}, errors.New("DingTalk is unavailable on this device.")
	}
	st, _ := c.store.ReadOnly()
	installed := st.Install(dingevents.AppID).Enabled
	if login {
		if err := c.dingTalkEvents.Login(ctx); err != nil {
			return dingevents.Runtime{}, err
		}
		if c.dingTalkChanged != nil {
			c.dingTalkChanged()
		}
	}
	runtime, err := c.dingTalkEvents.Status(ctx)
	runtime.Installed = installed
	return runtime, err
}

func (c *Service) removeDingTalkEvents() error {
	err := c.store.Update("connector_app.changed", "", "", func(st *state.State) error {
		st.SetInstalled(dingevents.AppID, false)
		for i := range st.Routines {
			r := &st.Routines[i]
			if r.Deleted || r.EventTrigger == nil || r.EventTrigger.Kind != routines.EventDingTalkKind {
				continue
			}
			t := *r.EventTrigger
			t.Profile = ""
			r.EventTrigger = &t
			r.Enabled, r.EventEnabledAt, r.ListenerStatus = false, "", ""
			r.EventGeneration++
			r.Revision++
			r.StateVersion++
			r.Updated = state.Now()
			if c.work.CancelUnstarted != nil {
				c.work.CancelUnstarted(st, r.ID, "The DingTalk app was removed.")
			}
		}
		return nil
	})
	if err == nil && c.work.Wake != nil {
		c.work.Wake()
	}
	return err
}
