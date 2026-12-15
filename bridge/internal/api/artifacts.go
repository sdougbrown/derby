package api

import "net/http"

// No authoritative artifact producer exists yet. Never serve unverified files.
func (s *CatalogService) BindArtifactRoute(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/artifacts/{artifactId}", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, r, notFoundError("artifact not found"))
	})
}
