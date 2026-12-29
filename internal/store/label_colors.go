package store

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"strings"
)

// LabelColors is the number of colors for labels in style.css.
const LabelColors = 18

// addLabelColors chooses a color for each label that has none.
func addLabelColors(ctx context.Context, tx *sql.Tx, items []InboxItem) error {
	colors, err := labelColors(ctx, tx)
	if err != nil {
		return err
	}
	for _, item := range items {
		for _, label := range item.Labels {
			name := strings.ToLower(label)
			if _, ok := colors[name]; ok {
				continue
			}
			colors[name] = chooseColor(colors, name)
			if _, err := change(ctx, tx, "save color of label", `INSERT INTO label_colors (name, color) VALUES (?, ?)`, name, colors[name]); err != nil {
				return err
			}
		}
	}
	return nil
}

// chooseColor returns the color that the fewest labels have. On a tie it takes the first one from a position that the hash
// of the name gives.
func chooseColor(colors map[string]int, name string) int {
	var used [LabelColors]int
	for _, color := range colors {
		used[color]++
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(name)) // never fails
	start := int(hash.Sum32() % LabelColors)
	best := start
	for i := range LabelColors {
		if color := (start + i) % LabelColors; used[color] < used[best] {
			best = color
		}
	}
	return best
}

func labelColors(ctx context.Context, tx *sql.Tx) (map[string]int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, color FROM label_colors`)
	if err != nil {
		return nil, fmt.Errorf("read the colors of labels: %w", err)
	}
	defer func() { _ = rows.Close() }() // rows.Err has its failure
	colors := map[string]int{}
	for rows.Next() {
		var name string
		var color int
		if err := rows.Scan(&name, &color); err != nil {
			return nil, fmt.Errorf("read the colors of labels: %w", err)
		}
		colors[name] = color
	}
	return colors, rows.Err()
}
