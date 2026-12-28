package api

import (
	"net/http"
	"strconv"
	"strings"

	"lk-network-lab/internal/physical"
)

func deviceRoutes(mux *http.ServeMux, c *physical.Controller) {
	const path = "/api/physical/"
	workspace := func(w http.ResponseWriter, proposal *physical.Design) {
		d, err := c.Workspace(proposal)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		send(w, 200, d)
	}
	save := func(w http.ResponseWriter, t physical.Topology, err error) {
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		send(w, 200, t)
	}
	mux.HandleFunc("POST "+path+"switch/preview", func(w http.ResponseWriter, r *http.Request) {
		var q physical.MoveRequest
		if !read(w, r, &q) {
			return
		}
		p, err := c.PreviewMove(q)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		send(w, 200, p)
	})
	mux.HandleFunc("POST "+path+"switch/run", func(w http.ResponseWriter, r *http.Request) {
		var q physical.MoveRequest
		if !read(w, r, &q) {
			return
		}
		v, err := c.StartMove(q)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		send(w, 202, v)
	})
	mux.HandleFunc("GET "+path+"network", func(w http.ResponseWriter, r *http.Request) { workspace(w, nil) })
	mux.HandleFunc("POST "+path+"network/check", func(w http.ResponseWriter, r *http.Request) {
		var d physical.Design
		if read(w, r, &d) {
			workspace(w, &d)
		}
	})
	mux.HandleFunc("POST "+path+"network", func(w http.ResponseWriter, r *http.Request) {
		var d physical.Design
		if !read(w, r, &d) {
			return
		}
		t, err := c.SaveDesign(d)
		save(w, t, err)
	})
	mux.HandleFunc("GET "+path+"network/versions/{revision}", func(w http.ResponseWriter, r *http.Request) {
		rev, _ := strconv.ParseUint(r.PathValue("revision"), 10, 64)
		v, err := c.Version(rev)
		if err != nil {
			fail(w, 404, err.Error())
			return
		}
		send(w, 200, v)
	})
	mux.HandleFunc("POST "+path+"network/restore", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Revision uint64 `json:"revision"`
			Version  uint64 `json:"version"`
		}
		if !read(w, r, &q) {
			return
		}
		t, err := c.Restore(q.Revision, q.Version)
		save(w, t, err)
	})
	mux.HandleFunc("POST "+path+"network/publish", func(w http.ResponseWriter, r *http.Request) {
		var q physical.Publish
		if !read(w, r, &q) {
			return
		}
		d, err := c.Publish(q)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		send(w, 202, d)
	})
	mux.HandleFunc("GET "+path+"devices", func(w http.ResponseWriter, r *http.Request) {
		filter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
		kind := r.URL.Query().Get("kind")
		v := physical.DesignFrom(c.Status().Topology)
		devices := []physical.Device{}
		for _, dev := range v.Network.Devices {
			fields := []string{dev.ID, dev.Name, dev.Kind, dev.Model, dev.IP, dev.SSID, dev.Notes}
			if (kind == "" || dev.Kind == kind) && strings.Contains(strings.ToLower(strings.Join(fields, " ")), filter) {
				devices = append(devices, dev)
			}
		}
		send(w, 200, map[string]any{"revision": v.Revision, "devices": devices})
	})
	mux.HandleFunc("GET "+path+"devices/{id}", func(w http.ResponseWriter, r *http.Request) {
		d, err := c.Device(r.PathValue("id"))
		if err != nil {
			fail(w, 404, err.Error())
			return
		}
		send(w, 200, d)
	})
	for suffix, action := range map[string]string{"": "add", "/{id}": "edit", "/{id}/delete": "delete"} {
		mux.HandleFunc("POST "+path+"devices"+suffix, func(w http.ResponseWriter, r *http.Request) {
			var q physical.DeviceEdit
			if !read(w, r, &q) {
				return
			}
			id := r.PathValue("id")
			if action == "add" {
				id = q.Device.ID
			}
			t, err := c.ChangeDevice(id, action, q)
			save(w, t, err)
		})
	}
}
