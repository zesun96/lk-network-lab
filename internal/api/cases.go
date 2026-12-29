package api

import (
	"errors"
	"net/http"
	"os"

	"lk-network-lab/internal/cases"
)

func (j *Jobs) WithCases(s *cases.Store) *Jobs { j.cases = s; return j }

func (j *Jobs) caseRoutes(m *http.ServeMux) {
	if j.cases == nil {
		return
	}
	m.HandleFunc("GET /api/cases", func(w http.ResponseWriter, r *http.Request) {
		send(w, 200, j.cases.List())
	})
	m.HandleFunc("POST /api/cases", func(w http.ResponseWriter, r *http.Request) {
		var d cases.Draft
		if !read(w, r, &d) {
			return
		}
		if err := d.Validate(); err != nil {
			fail(w, 400, err.Error())
			return
		}
		created, err := j.cases.Create(d)
		if errors.Is(err, cases.ErrFull) {
			fail(w, 409, err.Error())
			return
		}
		if err != nil {
			fail(w, 500, "could not create case")
			return
		}
		send(w, 201, created)
	})
	m.HandleFunc("GET /api/cases/{id}", func(w http.ResponseWriter, r *http.Request) {
		record, err := j.cases.Get(r.PathValue("id"))
		if errors.Is(err, os.ErrNotExist) {
			fail(w, 404, "no such case")
			return
		}
		if err != nil {
			fail(w, 500, "could not read case")
			return
		}
		send(w, 200, struct {
			cases.Record
			Groups []cases.Comparison `json:"groups"`
		}{record, cases.Compare(record.Trials)})
	})
	m.HandleFunc("POST /api/cases/{id}/run", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Fingerprint string `json:"fingerprint"`
			Repeat      int    `json:"repeat"`
			Compare     bool   `json:"compare"`
		}
		if !read(w, r, &req) {
			return
		}
		job, err := j.start(Request{Repeat: req.Repeat, Compare: req.Compare}, r.PathValue("id"), req.Fingerprint)
		if errors.Is(err, ErrBusy) || errors.Is(err, cases.ErrConflict) {
			fail(w, 409, err.Error())
			return
		}
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		send(w, 202, job)
	})
	m.HandleFunc("POST /api/cases/{id}/delete", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Fingerprint string `json:"fingerprint"`
		}
		if !read(w, r, &req) {
			return
		}
		id := r.PathValue("id")
		j.mu.Lock()
		defer j.mu.Unlock()
		if j.job.Active && j.job.CaseID == id {
			fail(w, 409, "case is running")
			return
		}
		err := j.cases.Delete(id, req.Fingerprint)
		if errors.Is(err, cases.ErrConflict) {
			fail(w, 409, err.Error())
			return
		}
		if err != nil {
			fail(w, 500, "could not delete case")
			return
		}
		send(w, 200, map[string]bool{"deleted": true})
	})
}
