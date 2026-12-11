package main

import (
	"database/sql"
	"fmt"
	"strings"
)

// dumpReasons prints the reason sentences Jev placed in a layer.
func dumpReasons(db *sql.DB, layer string) error {
	rows, err := db.Query(`SELECT user_text FROM steps WHERE user_text != ''`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var u string
		rows.Scan(&u)
		for _, t := range reasonSentences(u) {
			if cached(db, reasonQ, t) == layer {
				fmt.Println("-", strings.ReplaceAll(clip(t, 200), "\n", " "))
			}
		}
	}
	return nil
}
