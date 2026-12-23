package tests

import (
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"

	"app/bootstrap"
)

func New(t testing.TB, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	return NewWithOptions(t, nil, with...)
}

// NewWithOptions lets a test adjust the application options before the test
// client builds the app.
func NewWithOptions(t testing.TB, change func(*laravel.Options), with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()

	options := bootstrap.Options()
	if change != nil {
		change(&options)
	}

	with = append([]laraveltest.Option{
		laraveltest.Env(map[string]string{
			"APP_ENV":              "testing",
			"APP_DEBUG":            "true",
			"BCRYPT_ROUNDS":        "4",
			"BROADCAST_CONNECTION": "discard",
			"CACHE_STORE":          "memory",
			"FEATURE_STORE":        "memory",
			"INERTIA_SSR":          "false",
			"MAIL_MAILER":          "log",
			"OTEL_SDK_DISABLED":    "true",
			"QUEUE_CONNECTION":     "sync",
			"SEARCH_ENGINE":        "database",
			"SESSION_DRIVER":       "memory",
			"SMS_SENDER":           "log",
			"WORKFLOW_STORE":       "memory",
			"WAVETWIN_DATA_DIR":    t.TempDir(),
		}),
		laraveltest.RefreshDatabase,
	}, with...)

	return laraveltest.New(t, options, with...)
}
