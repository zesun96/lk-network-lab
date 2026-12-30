package api

import (
	"errors"
	"net/http"

	"lk-network-lab/internal/library"
	"lk-network-lab/internal/scenario"
)

func scenarioError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, library.ErrInvalid):
		fail(w, 400, err.Error())
	case errors.Is(err, library.ErrMissing):
		fail(w, 404, "场景已删除。可以将当前内容拷贝为新场景。")
	case errors.Is(err, library.ErrChanged):
		fail(w, 409, "其他窗口已修改此场景。请拷贝当前内容，或重新打开最新版本。")
	case errors.Is(err, library.ErrDuplicate):
		fail(w, 409, "我的场景中已有同名场景，请换一个名称。")
	case errors.Is(err, library.ErrFull):
		fail(w, 507, "场景库或单个场景已达容量上限。请先导出备份，再清理不需要的场景。")
	default:
		fail(w, 500, "场景读写失败，请检查实验室存储。")
	}
}

func (j *Jobs) scenarioRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/mesh-trace", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Plan    scenario.Plan `json:"scenario"`
			Primary string        `json:"primary"`
			Backup  string        `json:"backup"`
		}
		if !read(w, r, &input) {
			return
		}
		trace, err := input.Plan.Interconnect(input.Primary, input.Backup)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		send(w, http.StatusOK, trace)
	})
	mux.HandleFunc("GET /api/scenarios", func(w http.ResponseWriter, r *http.Request) {
		send(w, 200, j.scenarios.List())
	})
	mux.HandleFunc("GET /api/scenarios/{id}", func(w http.ResponseWriter, r *http.Request) {
		entry, err := j.scenarios.Get(r.PathValue("id"))
		if err != nil {
			scenarioError(w, err)
			return
		}
		send(w, 200, entry)
	})
	save := func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Revision string        `json:"revision"`
			Plan     scenario.Plan `json:"scenario"`
		}
		if !read(w, r, &input) {
			return
		}
		id := r.PathValue("id")
		entry, err := j.scenarios.Save(id, input.Revision, input.Plan)
		if err != nil {
			scenarioError(w, err)
			return
		}
		status := http.StatusOK
		if id == "" {
			status = http.StatusCreated
		}
		send(w, status, entry)
	}
	mux.HandleFunc("POST /api/scenarios", save)
	mux.HandleFunc("POST /api/scenarios/{id}", save)
	mux.HandleFunc("POST /api/scenarios/{id}/delete", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Revision string `json:"revision"`
		}
		if !read(w, r, &input) {
			return
		}
		id := r.PathValue("id")
		if err := j.scenarios.Delete(id, input.Revision); err != nil {
			scenarioError(w, err)
			return
		}
		send(w, 200, map[string]string{"deleted": id})
	})
}
