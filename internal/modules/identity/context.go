package identity

import "context"

type authenticatedUserContextKey struct{}

// WithAuthenticatedUser stores a locally synchronized MyCloud user in context.
func WithAuthenticatedUser(ctx context.Context, user User) context.Context {
	return context.WithValue(ctx, authenticatedUserContextKey{}, user)
}

// AuthenticatedUserFromContext returns the local MyCloud user established by
// the API authentication and identity-synchronization middleware.
func AuthenticatedUserFromContext(ctx context.Context) (User, bool) {
	user, ok := ctx.Value(authenticatedUserContextKey{}).(User)
	return user, ok
}
