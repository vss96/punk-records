package domain

import "errors"

var (
	// ErrNotFound indicates a requested entity or fact does not exist.
	ErrNotFound = errors.New("not found")
	// ErrInvalidInput indicates malformed or contradictory input parameters.
	ErrInvalidInput = errors.New("invalid input")
	// ErrConflict indicates a uniqueness or state conflict.
	ErrConflict = errors.New("conflict")
	// ErrUnauthorized indicates missing or invalid authentication credentials.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrForbidden indicates valid credentials that don't allow the operation.
	ErrForbidden = errors.New("forbidden")
	// ErrEmbeddingFailed indicates the embedding provider could not be reached, refused
	// a request, or returned an unusable vector.
	ErrEmbeddingFailed = errors.New("embedding provider failed")
)
