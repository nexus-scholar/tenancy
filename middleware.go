package tenancy

import (
	"context"
	"net/http"

	"go.laravel.com/queue"
)

// Middleware resolves and authorizes the tenant for each HTTP request, then
// runs the handler in a read-only tenant scope. The resolver must authenticate
// and authorize the tenant ID; this method does not infer access from the ID.
// A nil resolver or an already scoped request fails closed with ErrScope.
// Mount it using the standard net/http middleware pattern, including on a
// framework router that accepts http.Handler. Errors before the response starts
// are passed to onError; a nil onError returns HTTP 500. Once a response starts,
// an error cannot be written safely and onError is not called.
func (m *Manager) Middleware(resolve func(*http.Request) (string, error), onError func(http.ResponseWriter, *http.Request, error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handled := false
			var id string
			err := ErrScope
			if resolve != nil && r.Context().Value(scopeKey{}) == nil {
				id, err = resolve(r)
			}
			if err == nil {
				err = m.Read(r.Context(), id, func(ctx context.Context) error {
					handled = true
					next.ServeHTTP(w, r.WithContext(ctx))
					return nil
				})
			}
			if err != nil && !handled {
				if onError != nil {
					onError(w, r, err)
				} else {
					http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				}
			}
		})
	}
}

// RunJob runs a queued job in a read-only tenant scope. A queue worker should
// pass the authenticated or trusted tenant ID carried by its own job payload
// and use the callback context for database operations. No queue-specific
// interface is required. An already scoped context returns ErrScope.
func (m *Manager) RunJob(ctx context.Context, id string, fn func(context.Context) error) error {
	if ctx.Value(scopeKey{}) != nil {
		return ErrScope
	}
	return m.Read(ctx, id, fn)
}

// QueueMiddleware binds a trusted tenant to a read-only Laravel queue scope.
func (m *Manager) QueueMiddleware(id string) queue.Middleware {
	return func(ctx context.Context, next func(context.Context) error) error { return m.RunJob(ctx, id, next) }
}
