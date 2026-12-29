package connections

import (
	"context"

	"yobo/server/internal/connectors"
	"yobo/server/internal/connectors/catalog"
	"yobo/server/internal/connectors/hosted"
	dingevents "yobo/server/internal/eventapps/dingtalk"
	"yobo/server/internal/productcopy"
)

func (c *Service) Apps(_ context.Context) []connectors.ConnectorApp {
	st, _ := c.store.Snapshot()
	bundled := catalog.Apps()
	apps := make([]connectors.ConnectorApp, 0, len(bundled))
	known := make(map[string]bool, len(bundled))
	for _, app := range bundled {
		known[app.ID] = true
		app.Skills = c.skills.For(app.ID)
		app.Installed = st.Install(app.ID).Enabled
		provider := c.provider(app.ID)
		if _, cloud := provider.(*hosted.Provider); provider != nil && !cloud {
			app.Actions = connectors.Actions(app.ID)
		}
		if app.Actions == nil {
			app.Actions = []string{}
		}
		apps = append(apps, app)
	}
	const writingSummary = "Turn notes into a clear record of decisions and next steps."
	apps = append(apps, connectors.ConnectorApp{ID: connectors.WritingAppID, Name: "Writing", Description: writingSummary,
		Summary:   map[string]string{"en": writingSummary, "zh-CN": productcopy.Text("zh-CN", writingSummary), "zh-TW": productcopy.Text("zh-TW", writingSummary)},
		Installed: st.Install(connectors.WritingAppID).Enabled, Actions: []string{}, Skills: c.skills.For(connectors.WritingAppID)})
	if c.dingTalkEvents != nil {
		const summary = "Run an Agent when a DingTalk event matches your filters."
		known[dingevents.AppID] = true
		apps = append(apps, connectors.ConnectorApp{ID: dingevents.AppID, Name: "DingTalk", Description: summary,
			Summary:   map[string]string{"en": summary, "zh-CN": productcopy.Text("zh-CN", summary), "zh-TW": productcopy.Text("zh-TW", summary)},
			Installed: st.Install(dingevents.AppID).Enabled, Actions: []string{}, Skills: c.skills.For(dingevents.AppID)})
	}
	// Keep existing accounts manageable even if the connector is absent from this desktop build.
	for _, conn := range st.Connections {
		if known[conn.AppID] || conn.Status == "disconnected" || !connectors.ValidApp(conn.AppID) {
			continue
		}
		known[conn.AppID] = true
		name := conn.AppID
		legacyMail := name == "126" || name == "163"
		if legacyMail {
			name += " Mail"
		}
		apps = append(apps, connectors.ConnectorApp{ID: conn.AppID, Name: name,
			Installed: st.Install(conn.AppID).Enabled, CatalogDriven: !legacyMail, Connectable: legacyMail, Actions: []string{}})
	}
	return apps
}
