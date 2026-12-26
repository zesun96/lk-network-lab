package qa

import (
	"strings"
	"testing"
)

func TestRunBeforeSID(t *testing.T) {
	s := portal(t)
	admin := operator(t, s)
	q := Invite{Room: "qa-a", Build: "x\r\n", Seats: 2, Minutes: 30, Role: "subscriber", Mode: "direct"}
	req(t, s, op, admin, "/qa/invite", q, 400)
	q.Build = "rn-2.7.0+91"
	invite := body[struct {
		RunID string
		Codes []string
	}](t, req(t, s, op, admin, "/qa/invite", q, 200))
	if invite.RunID == "" || len(invite.Codes) != 2 {
		t.Fatal("batch missing")
	}
	_ = invitation(t, s, admin)
	login := func(i int) string {
		res := body[struct {
			Seat    Seat
			Session string
		}](t, req(t, s, client, "", "/qa/login", map[string]string{"code": invite.Codes[i]}, 200))
		if res.Seat.Build != q.Build || res.Seat.RunID != invite.RunID {
			t.Fatal("missing test identity")
		}
		return res.Session
	}
	a, b := login(0), login(1)
	join := body[struct{ JoinID string }](t, req(t, s, client, a, "/qa/join", struct{}{}, 200)).JoinID
	leave := map[string]string{"joinId": join, "failure": "unsanitized text"}
	req(t, s, client, a, "/qa/leave", leave, 400)
	leave["failure"] = "connect"
	req(t, s, client, b, "/qa/leave", leave, 403)
	req(t, s, client, a, "/qa/leave", leave, 200)
	req(t, s, client, a, "/qa/leave", map[string]string{"joinId": join}, 200)
	path := "/qa/run?id=" + invite.RunID
	req(t, s, client, a, path, nil, 403)
	req(t, s, op, admin, "/qa/run?id=", nil, 404)
	res := req(t, s, op, admin, path, nil, 200)
	for _, secret := range []string{"inviteHash", "sessionHash", a, b, invite.Codes[0], invite.Codes[1], "unsanitized text"} {
		if strings.Contains(res.Body.String(), secret) {
			t.Fatal("unexpected content in run report")
		}
	}
	run := body[struct{ Seats []Info }](t, res)
	if len(run.Seats) != 2 {
		t.Fatal("other invitation included")
	}
	var attempts []Attempt
	for _, u := range run.Seats {
		attempts = append(attempts, u.Attempts...)
		if len(u.Bindings) > 0 {
			t.Fatal("SID assigned to failed join")
		}
	}
	if len(attempts) != 1 || attempts[0].Join != join || attempts[0].Failure != "connect" || attempts[0].End < attempts[0].At {
		t.Fatal(attempts)
	}
	reload, err := openStore(s.cfg.State)
	if err != nil {
		t.Fatal(err)
	}
	accounts, _ := reload.list()
	count := 0
	for _, u := range accounts {
		count += len(u.Attempts)
	}
	if count != 1 {
		t.Fatal("failed join was not persisted")
	}
	if len(s.paths.list("")) > 0 {
		t.Fatal("failed path leaked")
	}
}
