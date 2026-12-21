package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestWeightsMigrationDefaultsToThree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:6] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 6`)
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x'),('q','v','main','x')`)
	db.Exec(`INSERT INTO subscriptions (name, token, created_at) VALUES ('a','t1','x'),('b','t2','x')`)
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []int64{1, 2} {
		w, err := s.Weights(p)
		if err != nil || len(w) != 2 || w[1] != 3 || w[2] != 3 {
			t.Fatalf("projet %d : %v %v", p, w, err)
		}
	}
	// Un projet créé après, un abonnement ajouté après : 3 partout.
	p, _ := s.CreateProject("r", "w", "main")
	sub, _ := s.CreateSubscription("c", "t3")
	all, err := s.AllWeights()
	if err != nil || len(all) != 3 {
		t.Fatalf("%v %v", all, err)
	}
	for pid, m := range all {
		if len(m) != 3 || m[sub.ID] != 3 {
			t.Fatalf("projet %d : %v", pid, m)
		}
	}
	if w, _ := s.Weights(p.ID); len(w) != 3 || w[1] != 3 {
		t.Fatal(w)
	}

	// Écriture : refus atomique d'une valeur hors bornes.
	if err := s.SetWeights(1, map[int64]int{1: 5, 2: 6}); err == nil {
		t.Fatal("6 accepté")
	}
	if w, _ := s.Weights(1); w[1] != 3 || w[2] != 3 {
		t.Fatalf("poids modifiés malgré l'erreur : %v", w)
	}
	if err := s.SetWeights(1, map[int64]int{99: 2}); !errors.Is(err, ErrNotFound) {
		t.Fatal("abonnement inconnu", err)
	}
	if err := s.SetWeights(99, map[int64]int{1: 2}); !errors.Is(err, ErrNotFound) {
		t.Fatal("projet inconnu", err)
	}
	if err := s.SetWeights(1, map[int64]int{1: 5, 2: 0}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if w, _ := s.Weights(1); w[1] != 5 || w[2] != 0 || w[3] != 3 {
		t.Fatalf("après réouverture : %v", w)
	}
	if w, _ := s.Weights(2); w[1] != 3 {
		t.Fatal(w)
	}
}
