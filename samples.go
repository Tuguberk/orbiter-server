package main

import (
	_ "embed"
	"fmt"
)

//go:embed examples/reflections.orb
var reflectionExample string

// samples sends fixed local fixtures through the same parser as Resend.
// It never contacts a mail provider or creates a public job-submission API.
func (a *App) samples() {
	for i, s := range []struct{ owner, title, cmd string }{
		{a.admin, "GF(5) · Arithmetic tables", "-v 3 -define F -finite_field -q 5 -end -with F -do -finite_field_activity -export_tables -end"},
		{"student@example.test", "GF(7) · Field construction", "-v 3 -define F -finite_field -q 7 -end"},
		{a.admin, "GF(5) · Reference sheet", "-v 3 -define F -finite_field -q 5 -end -with F -do -finite_field_activity -cheat_sheet_GF -end"},
		{"student@example.test", "Hamming graph · Automorphism group", "orbiter.out -v 2 -define G -graph -Hamming 3 2 -end\n-with G -do -graph_theoretic_activity -automorphism_group -end"},
		{"researcher@example.test", "Orthogonal reflections · CSV to PGL(4,2) report", reflectionExample},
	} {
		a.exec("INSERT OR IGNORE INTO users(email,state,created) VALUES(?,'approved',?)", s.owner, now())
		a.ingest(Mail{ID: fmt.Sprintf("sample-%d", i), From: s.owner, To: []string{a.inbox}, Subject: s.title, Text: "BEGIN ORBITER\n" + s.cmd + "\nEND ORBITER"})
	}
}
