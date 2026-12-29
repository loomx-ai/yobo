package catalog

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"errors"
	"sync"

	"yobo/server/assets"
	"yobo/server/internal/connectors"
)

//go:embed connector_catalog.zip
var connectorCatalogBundle []byte

type connectorCopy struct {
	Description map[string]string            `json:"description"`
	Overview    map[string]string            `json:"overview"`
	Tools       map[string]map[string]string `json:"tools"`
}

var desktopConnectorCopy = sync.OnceValue(func() map[string]connectorCopy {
	bundle, err := gzip.NewReader(bytes.NewReader(assets.ConnectorCopy))
	if err != nil {
		panic(err)
	}
	defer bundle.Close()
	var catalog map[string]connectorCopy
	if err := json.NewDecoder(bundle).Decode(&catalog); err != nil {
		panic(err)
	}
	return catalog
})

func Apps() []connectors.ConnectorApp { return desktopConnectorCatalog().Apps }

type connectorCatalog struct {
	Apps   []connectors.ConnectorApp
	Setups map[string]connectors.ConnectorSetup
}

var desktopConnectorArchive = sync.OnceValue(func() *zip.Reader {
	bundle, err := zip.NewReader(bytes.NewReader(connectorCatalogBundle), int64(len(connectorCatalogBundle)))
	if err != nil {
		panic(err)
	}
	return bundle
})

var desktopConnectorCatalog = sync.OnceValue(func() connectorCatalog {
	var catalog connectorCatalog
	file, err := desktopConnectorArchive().Open("catalog.json")
	if err != nil {
		panic(err)
	}
	defer file.Close()
	if err := json.NewDecoder(file).Decode(&catalog); err != nil {
		panic(err)
	}
	copy := desktopConnectorCopy()
	for i := range catalog.Apps {
		app := &catalog.Apps[i]
		setup := catalog.Setups[app.ID]
		app.Categories = setup.Categories
		app.Connectable = len(setup.Methods) > 0
		app.Summary = copy[app.ID].Description
	}
	return catalog
})

func ActionSchema(app, action string) (string, error) {
	file, err := desktopConnectorArchive().Open("actions/" + app + ".json")
	if err != nil {
		return "", errors.New("Connector schema is not available in this desktop build")
	}
	defer file.Close()
	var actions map[string]json.RawMessage
	if err := json.NewDecoder(file).Decode(&actions); err != nil {
		return "", err
	}
	result := actions[action]
	if len(result) == 0 {
		return "", errors.New("Unknown connector action")
	}
	if len(result) > 128<<10 {
		return "", errors.New("Connector schema is too large")
	}
	return string(result), nil
}

func Setup(app string) (connectors.ConnectorSetup, error) {
	setup, ok := desktopConnectorCatalog().Setups[app]
	if !ok {
		return connectors.ConnectorSetup{}, errors.New("Unknown connector")
	}
	return setup, nil
}

func Details(app string) (connectors.ConnectorSetup, error) {
	setup, err := Setup(app)
	if err != nil {
		return setup, err
	}
	copy := desktopConnectorCopy()[app]
	setup.Summary = copy.Description
	setup.Overview = copy.Overview
	file, err := desktopConnectorArchive().Open("actions/" + app + ".json")
	if err != nil {
		return setup, err
	}
	defer file.Close()
	var actions map[string]struct {
		Description string `json:"description"`
	}
	if err := json.NewDecoder(file).Decode(&actions); err != nil {
		return setup, err
	}
	setup.Tools = make(map[string]map[string]string, len(actions))
	for id, action := range actions {
		text := map[string]string{"en": action.Description}
		for locale, description := range copy.Tools[id] {
			text[locale] = description
		}
		setup.Tools[id] = text
	}
	return setup, nil
}
