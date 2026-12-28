package model

import "errors"

// AgentAccountingValidationError marks a request-domain validation failure.
// Controllers may return its sanitized message as HTTP 400; database and other
// unexpected errors must never be reflected to clients.
type AgentAccountingValidationError struct {
	err error
}

func (e *AgentAccountingValidationError) Error() string {
	if e == nil || e.err == nil {
		return "agent accounting request is invalid"
	}
	return e.err.Error()
}

func (e *AgentAccountingValidationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func agentAccountingValidationError(err error) error {
	if err == nil {
		return nil
	}
	var existing *AgentAccountingValidationError
	if errors.As(err, &existing) {
		return err
	}
	return &AgentAccountingValidationError{err: err}
}

func IsAgentAccountingValidationError(err error) bool {
	var target *AgentAccountingValidationError
	return errors.As(err, &target)
}
