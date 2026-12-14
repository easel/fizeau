package runtimesignals

import "github.com/easel/fizeau/internal/runtimeevidence"

type Signal = runtimeevidence.Signal
type ModelStatus = runtimeevidence.ModelStatus

const (
	StatusAvailable = runtimeevidence.StatusAvailable
	StatusDegraded  = runtimeevidence.StatusDegraded
	StatusExhausted = runtimeevidence.StatusExhausted
	StatusUnknown   = runtimeevidence.StatusUnknown
)
