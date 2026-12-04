package altinnmock

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// Mock plays the parts of Altinn that Altinnator calls, with the resources kept in memory, and the parts of Maskinporten
// that Texas calls for Altinnator
type Mock struct {
	mux      *http.ServeMux
	registry *registry
}

func New() *Mock {
	tokens := newTokens()
	m := &Mock{mux: http.NewServeMux(), registry: newRegistry()}
	resources := &resourceRegistry{registry: m.registry, tokens: tokens}

	m.mux.HandleFunc("GET "+resourcePath+"/{id}", resources.handleGet)
	m.mux.HandleFunc("POST "+resourcePath, resources.handleCreate)
	m.mux.HandleFunc("PUT "+resourcePath+"/{id}", resources.handleUpdate)
	m.mux.HandleFunc("GET "+resourcePath+"/{id}/policy", resources.handleGetPolicy)
	m.mux.HandleFunc("POST "+resourcePath+"/{id}/policy", resources.handlePolicy)
	m.mux.HandleFunc("PUT "+resourcePath+"/{id}/policy", resources.handlePolicy)
	m.mux.HandleFunc("GET /authentication/api/v1/exchange/maskinporten", handleExchange(tokens))
	m.mux.HandleFunc("POST /token", handleMaskinportenToken)
	m.mux.HandleFunc("GET /jwk", handleMaskinportenKeys)
	m.mux.HandleFunc("GET /.well-known/oauth-authorization-server", handleMaskinportenMetadata)
	// Not Altinn's: SetResource and SetPolicy for tests that reach the mock in a cluster, which can't call them
	m.mux.HandleFunc("PUT /mock/resource/{id}", m.handleSetResource)
	m.mux.HandleFunc("PUT /mock/resource/{id}/policy", m.handleSetPolicy)
	return m
}

func (m *Mock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mux.ServeHTTP(w, r)
}

// Resource is the newest version of the resource, as Altinn returns it, with versionId as an int64
func (m *Mock) Resource(id string) (map[string]any, bool) {
	return m.registry.get(id)
}

// SetResource makes the resource the newest version of the one with its identifier, creating it if there is none,
// like a change made in Altinn Studio. The resource is kept as Altinn would keep it, but none of Altinn's checks are
// made
func (m *Mock) SetResource(resource map[string]any) error {
	if _, ok := resource["identifier"].(string); !ok {
		return errors.New("the resource has no identifier")
	}
	copied, err := deepCopy(resource)
	if err != nil {
		return err
	}
	m.registry.put(keepAsAltinn(copied))
	return nil
}

// SetPolicy gives the resource this policy, like a change made in Altinn Studio, without Altinn's checks
func (m *Mock) SetPolicy(id string, policy []byte) error {
	if !m.registry.setPolicy(id, policy) {
		return fmt.Errorf("there is no resource %s", id)
	}
	return nil
}

func (m *Mock) handleSetResource(w http.ResponseWriter, r *http.Request) {
	var resource map[string]any
	if err := json.NewDecoder(r.Body).Decode(&resource); err != nil {
		http.Error(w, "the resource is not JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if id := r.PathValue("id"); resource["identifier"] != id {
		http.Error(w, "the resource's identifier must be "+id, http.StatusBadRequest)
		return
	}
	if err := m.SetResource(resource); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Mock) handleSetPolicy(w http.ResponseWriter, r *http.Request) {
	policy, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := m.SetPolicy(r.PathValue("id"), policy); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
