// SPDX-License-Identifier: AGPL-3.0-or-later

package defuddle

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/asciimoo/nogon/config"
	"github.com/asciimoo/nogon/server/extractor/sdk"
)

func TestOptionMetadata(t *testing.T) {
	e := newExtractor(t, map[string]any{"binary": "/custom/bridge", "timeout": int64(45)})
	if e.binary() != "/custom/bridge" || e.timeout() != 45*time.Second || cap(e.jobSlots) != 2 {
		t.Fatalf("unexpected applied settings: %v, slots: %d", e.GetConfig(), cap(e.jobSlots))
	}
	defaults := (&DefuddleExtractor{}).GetConfig().Options
	for _, option := range e.OptionMetadata() {
		if err := option.Validate(); err != nil {
			t.Errorf("%s: %v", option.Key, err)
		}
		if option.Default != defaults[option.Key] {
			t.Errorf("%s: configuration changed the declared default", option.Key)
		}
		if option.Key == "binary" && (option.ReadOnlyReason == "" || option.Schema.Sensitivity != "secret") {
			t.Error("executable must be file managed and redacted")
		}
	}
}

func TestSetConfigRejectsInvalidSettings(t *testing.T) {
	e := newExtractor(t, map[string]any{"max_concurrent_jobs": 0})
	for key, values := range map[string][]any{
		"binary":              {"", "invalid\x00path", false},
		"timeout":             {-1, 0, 0.5, 86401, "10"},
		"max_concurrent_jobs": {1025},
	} {
		for _, value := range values {
			err := e.SetConfig(&sdk.Config{Options: map[string]any{key: value}})
			if field, ok := errors.AsType[config.FieldError](err); !ok || field.Path != "extractors.defuddle.options."+key {
				t.Errorf("%s = %#v: want field error, got %v", key, value, err)
			}
		}
	}
	if !e.GetConfig().Enable || e.jobSlots != nil {
		t.Fatal("invalid configuration replaced the previous unlimited job setting")
	}
}

func TestCanceledWhileWaitingForBridge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newExtractor(t, map[string]any{"max_concurrent_jobs": 1})
		e.jobSlots <- struct{}{}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		d := &sdk.Document{URL: "https://example.com/", HTML: "<p>Example</p>"}
		result := e.ExtractContext(ctx, d)
		if result.Decision() != sdk.ExtractorAbort || !errors.Is(result.Err(), context.DeadlineExceeded) {
			t.Fatalf("queued extraction returned %v, %v", result.Decision(), result.Err())
		}
	})
}
