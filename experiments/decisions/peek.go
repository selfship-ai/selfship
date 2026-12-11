package main

import (
	"database/sql"
	"fmt"
	"strings"
)

// peek prints a sample of labelled responses, for a manual quality check.
func peek(db *sql.DB) error {
	rows, err := db.Query(`SELECT agent_last, next_user FROM steps WHERE next_user != '' ORDER BY random()`)
	if err != nil {
		return err
	}
	defer rows.Close()
	n := 0
	for rows.Next() && n < 14 {
		var last, next string
		rows.Scan(&last, &next)
		closing := tail(last, 1500)
		offer := cached(db, offerQ, "[Agent, end of reply]\n"+closing)
		if offer == "" || offer == "none" {
			continue
		}
		state := "[Agent, end of reply]\n" + closing + "\n\n[Person, next message]\n" + tail(next, 2000)
		n++
		fmt.Printf("--- offer=%s resp=%s why=%s\nAGENT: %s\nPERSON: %s\n", offer, cached(db, respQ, state), cached(db, whyQ, state),
			strings.ReplaceAll(tail(last, 260), "\n", " "), strings.ReplaceAll(clip(next, 200), "\n", " "))
	}
	return nil
}
