package demo

import (
	"github.com/asphodel-labs/taskhub/internal/git"
	"github.com/asphodel-labs/taskhub/internal/store"
)

var first = 0

// longResult has everything that a text of an agent can have.
const longResult = `| Size of the file | Before | Now |
|---|---:|---:|
| 1.9 GB | 41 s | 38 s |
| 3 GB | failed | 62 s |
| 40 GB | failed | 13 min |

### What changed

1. The size is kept in 64 bits, in the archive too.
2. A backup that fails says **which file** it was.
3. Old archives can still be read.

` + "```go\ntype entry struct {\n\tname string\n\tsize int64 // was int32\n}\n```" + `

> Archives written from now on cannot be read by version 1.

The pull request is [#59](https://example.com/backup/pull/59), see also https://example.com/backup/commit/4be1c09d2f77.`

// planDocument has every kind of block that a note can belong to.
const planDocument = `---
title: Gift cards
status: draft
---

# Sell gift cards in the shop

A customer buys a card for a fixed amount and gets its code by e-mail.
The code works like money at the checkout until it is used up.

## What changes

- Three amounts: 25, 50 and 100
- The code is sent at once
  - again on request, from the order page
- A card is valid for three years

| Step | Days | Risk |
|---|---:|---|
| Table for cards | 1 | low |
| Checkout | 3 | a card that pays only a part |
| E-mail | 1 | low |

### Checkout

1. The customer types the code.

2. The shop takes the amount off the total.

> A card never pays for another card.

` + "```sql\nCREATE TABLE cards (\n    code TEXT PRIMARY KEY,\n    rest INTEGER NOT NULL CHECK (rest >= 0)\n);\n```" + `

---

Not in this plan: cards with a free amount, and printed cards.
`

const diffDocument = `diff --git a/list.go b/list.go
index 3f1c2aa..9b07e51 100644
--- a/list.go
+++ b/list.go
@@ -12,5 +12,9 @@ func list(w io.Writer, backups []backup) error {
 	for _, b := range backups {
-		fmt.Fprintf(w, "%s  %s\n", b.name, b.size)
+		age := time.Since(b.at).Round(time.Hour)
+		fmt.Fprintf(w, "%s  %s  %s\n", b.name, b.size, age)
 	}
+	if len(backups) == 0 {
+		fmt.Fprintln(w, "No backups yet.")
+	}
 	return nil
 }
`

// steps are the sample work, the oldest first. Everything in it is made up. Tasks get their numbers in the
// order of start.
var steps = []step{
	start(230, "web/shop", "Product list loads slowly", "the product list takes 4 seconds to load, find out why and fix it"),
	stage(228, 1, "analyzing", "Measuring which request is slow", 50),
	start(222, "web/docs", "Broken links in the setup guide", "check all links in the setup guide"),
	stage(221, 2, "implementing", "Following each link in the guide", 15),
	finishOn(208, 2, store.Branch{Name: "main", Commit: "2", Place: git.Merged}, "Four links were broken, all in the section about Linux. They point to the new pages now, and a check in the build finds broken links from now on."),
	stage(205, 1, "implementing", "The list asks for each picture separately; joining the requests", 25),
	finish(182, 1, store.ResultGood, "The list loads in **0.6 seconds** instead of 4. It asked for the pictures one by one, now they come with the list. Merged as [#214](https://example.com/shop/214)."),
	start(178, "tools/backup", "Nightly backup fails on large files", "the nightly backup stops at files over 2 GB"),
	stage(176, 3, "analyzing", "Reproducing it with a file of 3 GB", 30),
	start(170, "tools/backup", "Show the size of each backup", "list should show how big each backup is"),
	stage(169, 4, "implementing", "Adding a column to the list", 10),
	pull(159, 4, store.PullStatus{Title: "Show the size of each backup", State: "MERGED", Checks: "SUCCESS", Review: "APPROVED"}, "https://github.com/example/backup/pull/58"),
	finish(158, 4, store.ResultGood, "`backup list` shows the size of each backup and the total below. Merged as #58."),
	ask(155, "which projects have open work right now?", "Two:\n\n- **tools/backup**: #3, the nightly backup fails on large files\n- nothing in **web/shop** and **web/docs**, their tasks are finished"),
	stage(150, 3, "implementing", "The file size is kept in 32 bits; changing it to 64", 25),
	pull(132, 3, store.PullStatus{Title: "Keep the file size in 64 bits", State: store.PullOpen, Checks: "FAILURE", Mergeable: "CONFLICTING", Review: "REVIEW_REQUIRED"}, "https://github.com/example/backup/pull/59"),
	finishOn(131, 3, store.Branch{Name: "large-files", Commit: "3", Place: git.Unmerged, Missing: 3}, "Files of any size are backed up. The size was kept in 32 bits. The backup of last night ran again and is complete.\n\n"+longResult),
	confirm(130, 3),

	start(131, "web/shop", "Move the shop to the new payment service", "move payments to the new service, keep the old one as a fallback until next week"),
	stage(129, 5, "planning", "Reading how both services report a failed payment", 150),
	plan(120, 5, 0, "compare both services", "add the new service next to the old one", "test every kind of failed payment", "switch new orders over"),
	start(118, "web/shop", "Try the new image format", "try AVIF for the product pictures, is it worth it?"),
	stage(117, 6, "analyzing", "Converting 200 pictures to compare them", 20),
	plan(106, 5, 1, "compare both services", "add the new service next to the old one", "test every kind of failed payment", "switch new orders over"),
	stage(105, 5, "implementing", "Adding the new service next to the old one", 100),
	finish(96, 6, store.ResultBad, "Not worth it now: the pictures are 18% smaller, but the build takes 11 minutes longer. Nothing was changed."),
	start(94, "web/docs", "Search does not find words with accents", "search on the docs page doesn't find words with accents, e.g. résumé"),
	pull(93, 7, store.PullStatus{Title: "Find words with accents", State: store.PullOpen, Draft: true, Checks: "SUCCESS", Mergeable: "MERGEABLE", Review: "CHANGES_REQUESTED", Unresolved: 2, Comments: 1}, "https://github.com/example/docs/pull/31"),
	tell(93, 7, "The index keeps accents, and the search box removes them. So `résumé` is looked up as `resume` and nothing matches."),
	stage(92, 7, "analyzing", "Trying the search with ten words from the docs", 50),
	plan(88, 7, 0, "find out why accents break the search", "make both forms match", "rebuild the index", "review and full tests", "pull request"),
	need(84, 7, store.SourceNeed, "Should a search for `resume` also find **résumé**?", &first, "Yes, both ways (Recommended)", "No, only the exact word"),
	overtaken(83, 7, "No, only the exact word", "What about letters such as ß and ø?", "Treat ß as ss and ø as o (Recommended)", "Leave them as they are"),
	reply(80, 7, "ß as ss, and leave ø alone. And yes to my earlier question: both ways, please"),
	plan(75, 7, 2, "find out why accents break the search", "make both forms match", "rebuild the index", "review and full tests", "pull request"),
	start(72, "tools/backup", "Restore a single file from a backup", "I want to restore one file without unpacking the whole backup"),
	stage(70, 8, "planning", "Looking at how the archive is built", 90),
	write(68, 8, "it should also work for a whole folder"),
	plan(66, 8, 0, "read the list of files in a backup", "restore one file", "ask before a newer file is replaced", "help text and tests"),
	stage(60, 7, "reviewing", "Both forms match now; the change is being reviewed", 14),
	plan(58, 7, 3, "find out why accents break the search", "make both forms match", "rebuild the index", "review and full tests", "pull request"),
	plan(52, 5, 2, "compare both services", "add the new service next to the old one", "test every kind of failed payment", "switch new orders over"),
	stage(51, 5, "implementing", "Testing refused cards, timeouts and double clicks", 110),
	start(47, "web/shop", "Wrong delivery date at checkout", "checkout shows the delivery date one day too early when you order late in the evening"),
	stage(46, 9, "analyzing", "Placing test orders around midnight", 60),
	stage(42, 8, "implementing", "Reading the list of files works; restoring one file is next", 120),
	plan(41, 8, 1, "read the list of files in a backup", "restore one file", "ask before a newer file is replaced", "help text and tests"),
	step{40, func(f *filler) error { return f.store.SetAutopilot(f.ctx, 8, true) }},
	need(39, 8, store.SourceNeed, "The file on disk is newer than the one in the backup. What should happen?", &first, "Ask before it is replaced (Recommended)", "Keep both files"),
	autopilot(39, 8),
	plan(38, 9, 1, "find the wrong date", "use the time of the warehouse", "show it to you", "pull request"),
	start(34, "web/shop", "Upgrade the test browser", "update the browser that the tests use to the current version"),
	pull(33, 10, store.PullStatus{Title: "Upgrade the test browser", State: store.PullOpen, Checks: "PENDING", Mergeable: "MERGEABLE", Review: "APPROVED", Queued: true}, "https://github.com/example/shop/pull/217"),
	stage(33, 10, "waiting", "The full test run in CI takes about half an hour; it merges when the run is green.", 45),
	start(29, "web/docs", "Which pages does nobody read?", "which docs pages were not opened in the last 90 days?"),
	stage(28, 11, "analyzing", "Counting page views from the server logs", 15),
	start(26, "tools/backup", "Clean up old log files", "delete backup logs older than a month"),
	stage(25, 12, "implementing", "Writing the clean-up as a part of the nightly job", 25),
	finish(17, 11, store.ResultAnswer, "Of 64 pages, 9 were not opened in the last 90 days. Six of them describe version 1, which is no longer supported:\n\n- setup for version 1\n- moving from version 1 (3 pages)\n- old command reference (2 pages)\n\nThe other three are about printing."),
	start(22, "web/docs", "Shorten the install page", "the install page is too long, cut it to what a new user needs"),
	stage(21, 13, "planning", "Reading what new users ask most", 20),
	need(20, 13, store.SourceNeed, "The page has a part about building from source. Move it or delete it?", nil, "Move it to its own page", "Delete it"),
	unproven(18, 13, "Move it to its own page"),
	lose(14, 12),
	failedStart(13, 12, "keep the logs of failed backups, whatever their age"),
	start(13, "web/shop", "Sell gift cards", "we want to sell gift cards, make a plan first"),
	review(12, 14, store.Document{Name: "docs/plans/gift-cards.md", Kind: store.DocumentMarkdown, Body: planDocument, Questions: []store.DocumentQuestion{
		{From: 13, To: 13, Text: "Are these the right amounts?", Options: []string{"Yes (Recommended)", "Add 10 as well"}, Recommended: &first},
		{From: 28, To: 28, Text: "What happens with the rest if a card pays **only a part**?", Options: []string{"It stays on the card (Recommended)", "It is lost"}, Recommended: &first},
		{From: 41, To: 41, Text: "What should the shop call such a card?"},
	}}, "Is this plan right? I start with the table when you approve it.", "Approve"),
	start(12, "tools/backup", "Show the age of each backup", "list should also show how old a backup is"),
	review(12, 15, store.Document{Name: "age.diff", Kind: store.DocumentDiff, Body: diffDocument}, "May I push this change to a branch and open a pull request?", "Yes, push it", "No, change it first"),
	plan(12, 9, 2, "find the wrong date", "use the time of the warehouse", "show it to you", "pull request"),
	stage(11, 9, "reviewing", "The date is right in all test orders", 25),
	second(10, 9, "Would you like to run the following command?\n\nReason: Do you want to run the test orders again?\n\n$ go test ./internal/orders -run 'TestShip*'",
		"Yes, proceed (y)", "Yes, and don't ask again for commands that start with `go test` (p)", "No, and tell Codex what to do differently (esc)"),
	writeUncertain(10, 8, "show how long it takes for a big archive"),
	waits(9, 8, "and mention it in the help text", ""),
	needWithPicture(9, 9, "Orders after 18:00 now show the date of **the day after tomorrow**, because the warehouse packs until 18:00. Should the page also say why?\n\n- the picture shows the page before and after the change\n- the date is right for all 40 test orders",
		"Yes, add a short line below the date (Recommended)", "No, only the right date", "Show a countdown to 18:00 instead"),
	offer(6, 7, "yes, merge it when the tests are green"),
	silent(5, 13, "I moved the part about building from source to its own page and cut the rest from 1400 to 520 words. Two links point to the old headings. I can keep the old headings as anchors, or change the links in the other pages."),
	question(4, 10, "is it still worth waiting for the browser upgrade?", "Is the test run close to its end? The user asks whether to wait."),
	need(3, 5, store.SourcePermission, "Claude wants to run:\nnpm run test:payments -- --live-sandbox --grep '*declined*'", nil,
		"Yes", "Yes, and always allow Bash(npm run test:payments *) (this session)", "Yes, and always allow Bash(npm run test:payments *) (this repository)", store.AnswerNo),
	form(2, "web/shop", "Remember the last delivery address", "the checkout should remember where I sent my last order",
		"**Goal:** A customer who orders again does not type the delivery address a second time.\n\n**Expected:**\n- The checkout starts with the address of the last order.\n- The customer can change it before the order is sent.\n\n**Open:** Is the address also remembered for a customer without an account?"),
	propose(2, 9, "web/shop", "Show the packing time on the product page", "The order page now knows that the warehouse packs until 18:00. Show the same on the product page: \"Order by 18:00, it leaves today.\"\n\nThis is optional. The date itself comes from the same function as on the order page."),
	unfinished(1, "web/docs", "Dark mode for the code examples", "code examples are too bright in dark mode, see the picture", ". And the footer has last year in it"),
	waits(0, 0, "what did we finish today?", "The input line of the session is not empty. It has “$”. If it stays the same for 30 seconds, the hub sets it aside. It comes back after this message."),
}
