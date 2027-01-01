package review

import (
	"context"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func reviewWith(client Client, reader FileReader, files []change.File, caps Caps) (Result, error) {
	return reviewed(context.Background(), client, reader, known(), files, report.LevelWarn, caps)
}

func known() *redact.Redactor {
	r := redact.New()
	r.Register(registered)
	return r
}
