package execution

import (
	_ "embed"
	"encoding/json"
)

//go:embed testdata/chinese.json
var chineseFixtureData []byte

var testChinese = func() map[string]string {
	var fixtures map[string]string
	if err := json.Unmarshal(chineseFixtureData, &fixtures); err != nil {
		panic(err)
	}
	return fixtures
}()
