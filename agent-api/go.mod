module agent-api

go 1.25.0

require terminal-lobby/authuser v0.0.0

replace terminal-lobby/authuser => ../authuser

require terminal-lobby/sessionio v0.0.0

replace terminal-lobby/sessionio => ../sessionio

require terminal-lobby/telemetry v0.0.0

replace terminal-lobby/telemetry => ../telemetry

require terminal-lobby/clipstore v0.0.0

replace terminal-lobby/clipstore => ../clipstore

require terminal-lobby/t3client v0.0.0

require (
	github.com/ViktorBarzin/telemetry/go v0.2.0 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/getsentry/sentry-go v0.50.0 // indirect
	github.com/google/uuid v1.3.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	github.com/segmentio/analytics-go/v3 v3.4.0 // indirect
	go.opentelemetry.io/otel v1.46.0 // indirect
	go.opentelemetry.io/otel/trace v1.46.0 // indirect
	golang.org/x/sync v0.22.0 // indirect
	golang.org/x/sys v0.47.0 // indirect
	golang.org/x/text v0.41.0 // indirect
)

replace terminal-lobby/t3client => ../t3client

require (
	github.com/jackc/pgx/v5 v5.13.0
	terminal-lobby/inboxwire v0.0.0
)

replace terminal-lobby/inboxwire => ../inboxwire
