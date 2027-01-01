package env

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestCheckoutMustStart(t *testing.T) {
	for _, tc := range []struct {
		state           string
		imageOnly, fail bool
	}{
		{provider.NotStarted, false, true}, {"exited", false, true}, {"", false, true}, {"running", false, false}, {provider.NotStarted, true, false},
	} {
		m := &schema.Manifest{Services: []schema.Service{
			{Name: "helper", Kind: schema.ServiceWeb, Build: &schema.Build{Strategy: schema.BuildImage, Image: "tools/view"}},
			{Name: "server", Kind: schema.ServiceWorker, Optional: true},
		}}
		if tc.imageOnly {
			m.Services[1].Build = m.Services[0].Build
		}
		o := &Orchestrator{opts: Options{Manifest: m, Root: t.TempDir(), Redactor: redact.New()}}
		sharing(o, true)
		result := provider.Env{Services: []provider.RunningService{{Name: "helper", Ready: true, URL: "http://localhost:3000"}}}
		if tc.state != "" {
			result.Services = append(result.Services, provider.RunningService{Name: "server", State: tc.state, Ready: tc.state == "running"})
		}
		_, err := o.shareStart(result, nil)
		if tc.fail {
			require.ErrorContains(t, err, "server")
		} else {
			require.NoError(t, err)
		}
	}
}

func TestStartTrace(t *testing.T) {
	for _, cause := range []string{"TypeError: missing setting", "java.lang.IllegalArgumentException: missing setting", "ValueError: missing setting", "boot.rb:1:in 'load': missing setting (RuntimeError)", "sh: 1: git: not found", ""} {
		o := &Orchestrator{opts: Options{Redactor: redact.New()}}
		sharing(o, true)
		require.True(t, o.opts.Redactor.Register("hide-this-value"))
		detail := "banner\n" + cause + "\n    start(hide-this-value)\n" + strings.Repeat("    at boot()\n", 80) + "last frame"
		result, err := o.shareStart(provider.Env{Services: []provider.RunningService{{Name: "server", Detail: detail}}}, nil)
		require.NoError(t, err)
		got := result.Services[0].Detail
		require.LessOrEqual(t, len(strings.Split(got, "\n")), 12)
		require.NotContains(t, got, "banner")
		require.NotContains(t, got, "hide-this-value")
		require.Contains(t, got, "last frame")
		if cause != "" {
			require.Contains(t, got, cause+"\n    start(")
		} else {
			require.NotContains(t, got, "start(")
		}
	}
	o := &Orchestrator{opts: Options{Redactor: redact.New()}}
	sharing(o, true)
	detail := "Error: invalid record\nDETAIL: secret\n" + strings.Repeat("at boot\n", 80) + "Error: private"
	result, _ := o.shareStart(provider.Env{Services: []provider.RunningService{{Detail: detail}}}, nil)
	require.NotContains(t, result.Services[0].Detail, "private")
	require.Contains(t, result.Services[0].Detail, redact.LeftOut)
}

func TestStartTraceIgnoresPackageManagerFooter(t *testing.T) {
	detail := "TypeError: missing port\n  readPort()\n" + strings.Repeat("    at process.run (index.js:123)\n", 80) + "npm error code 1\nnpm error command failed\n"
	got := startExcerpt(detail)
	require.Contains(t, got, "TypeError: missing port\n  readPort()")
	require.Contains(t, got, "npm error code 1")
}
