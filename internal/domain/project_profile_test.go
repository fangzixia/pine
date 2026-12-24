package domain

import (
	"strings"
	"testing"
)

func TestProjectProfilesDifferentiateWebCLIAndBackend(t *testing.T) {
	webProf := ProfileForProjectType("web")
	if !webProf.SupportsWebPreview || !webProf.SupportsVisualCheck || webProf.SupportsCLITrial {
		t.Fatalf("unexpected web profile flags: %+v", webProf)
	}
	cliProf := ProfileForProjectType("cli")
	if cliProf.SupportsWebPreview || cliProf.SupportsVisualCheck || !cliProf.SupportsCLITrial {
		t.Fatalf("unexpected cli profile flags: %+v", cliProf)
	}
	for _, c := range cliProf.DefaultCriteria("批量重命名工具") {
		if strings.Contains(c, "手机") || strings.Contains(c, "页面") {
			t.Fatalf("cli default criteria must not contain web UI assumptions: %q", c)
		}
	}
	apiProf := ProfileForProjectType("backend")
	if apiProf.SupportsWebPreview || !apiProf.SupportsAPITrial {
		t.Fatalf("unexpected backend profile flags: %+v", apiProf)
	}
	for _, c := range apiProf.DefaultCriteria("订单状态回调") {
		if strings.Contains(c, "手机") {
			t.Fatalf("backend default criteria must not contain mobile screen assumptions: %q", c)
		}
	}
}
