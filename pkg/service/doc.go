// Package service is the optional once service, both ends of its HTTP API:
// Server, what `once serve` runs, keeps claims through pkg/claim for pods
// that can't keep their own (claim.Local); Client, what `once run --url`
// uses, calls it. Every request carries the caller's service account token,
// checked with a TokenReview (TokenReview, Caller), so a claim always lives
// in the caller's namespace.
package service
