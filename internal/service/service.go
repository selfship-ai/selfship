package service

import "context"

// Runner is a long-lived component started by the main process.
type Runner interface {
	Name() string
	Run(ctx context.Context) error
}
