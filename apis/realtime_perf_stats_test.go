package apis_test

import (
	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
)

func perfFrontierStats(app core.App) map[string]int64 { return apis.FrontierStats(app) }
