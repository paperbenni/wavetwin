package web

import (
	"go.laravel.com/inertia"
	fw "go.laravel.com/web"

	"app/services"
)

// Share returns the Inertia props shared by every page.
func Share(r *fw.Request) (inertia.Props, error) {
	svc := services.From(r)
	return inertia.Props{
		"auth": map[string]any{
			"enabled": svc.AuthEnabled(),
		},
		"libraries": svc.LibrarySummaries(),
	}, nil
}
