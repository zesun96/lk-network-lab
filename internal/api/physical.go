package api

import (
	"net/http"

	"lk-network-lab/internal/physical"
)

// WithPhysical attaches a persistent inventory. Gateway traffic never uses
// these browser routes or the Observer reverse proxy.
func (j *Jobs) WithPhysical(c *physical.Controller) *Jobs { j.physical = c; return j }

func (j *Jobs) physicalRoutes(mux *http.ServeMux) {
	c := j.physical
	if c == nil {
		return
	}
	deviceRoutes(mux, c)
	mux.HandleFunc("GET /api/physical/status", func(w http.ResponseWriter, r *http.Request) { send(w, 200, c.Status()) })
	mux.HandleFunc("GET /api/physical/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		data, err := c.Report(r.PathValue("id"))
		if err != nil {
			fail(w, 404, "physical report not found")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	})
	mux.HandleFunc("POST /api/physical/topology", func(w http.ResponseWriter, r *http.Request) {
		var t physical.Topology
		if !read(w, r, &t) {
			return
		}
		saved, err := c.Update(t)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		send(w, 200, saved)
	})
	mux.HandleFunc("POST /api/physical/preview", func(w http.ResponseWriter, r *http.Request) {
		var q physical.Request
		if !read(w, r, &q) {
			return
		}
		p, err := physical.Compile(c.Status().Topology, q)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		send(w, 200, p)
	})
	mux.HandleFunc("POST /api/physical/run", func(w http.ResponseWriter, r *http.Request) {
		var q physical.Request
		if !read(w, r, &q) {
			return
		}
		started, err := c.Start(q)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		send(w, 202, started)
	})
	mux.HandleFunc("POST /api/physical/stop", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ID string `json:"id"`
		}
		if !read(w, r, &q) {
			return
		}
		if err := c.Stop(q.ID); err != nil {
			fail(w, 409, err.Error())
			return
		}
		send(w, 200, map[string]bool{"ok": true})
	})
}
