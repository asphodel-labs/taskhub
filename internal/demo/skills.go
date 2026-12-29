package demo

import (
	"context"

	"github.com/asphodel-labs/taskhub/internal/skills"
)

// Skills returns the same sample skills for each project.
func Skills(context.Context, string) ([]skills.Skill, error) {
	return []skills.Skill{
		{Name: "commit", Description: "Commit the changes with a message in the style of the project"},
		{Name: "changelog", Description: "Write the changelog since the last release", Hint: "[version]"},
		{Name: "deploy", Description: "Deploy the project to the test server and check that it answers", Hint: "[branch]"},
		{Name: "review:pr", Description: "Review a pull request: architecture, tests, unrelated changes", Hint: "<number>"},
		{Name: "review:writing-style", Description: "Check a text for a direct and short style"},
	}, nil
}
