package demo

import (
	"github.com/asphodel-labs/taskhub/internal/store"
)

var first = 0

// steps are the sample work, the oldest first. Everything in it is made up. Tasks get their numbers in the
// order of start.
var steps = []step{
	start(230, "web/shop", "Product list loads slowly", "the product list takes 4 seconds to load, find out why and fix it"),
	stage(228, 1, "analyzing", "Measuring which request is slow", 50),
	start(222, "web/docs", "Broken links in the setup guide", "check all links in the setup guide"),
	stage(221, 2, "implementing", "Following each link in the guide", 15),
	finish(208, 2, store.ResultGood, "Four links were broken, all in the section about Linux. They point to the new pages now, and a check in the build finds broken links from now on."),
	stage(205, 1, "implementing", "The list asks for each picture separately; joining the requests", 25),
	finish(182, 1, store.ResultGood, "The list loads in **0.6 seconds** instead of 4. It asked for the pictures one by one, now they come with the list. Merged as [#214](https://example.com/shop/214)."),
	start(178, "tools/backup", "Nightly backup fails on large files", "the nightly backup stops at files over 2 GB"),
	stage(176, 3, "analyzing", "Reproducing it with a file of 3 GB", 30),
	start(170, "tools/backup", "Show the size of each backup", "list should show how big each backup is"),
	stage(169, 4, "implementing", "Adding a column to the list", 10),
	finish(158, 4, store.ResultGood, "`backup list` shows the size of each backup and the total below. Merged as #58."),
	ask(155, "which projects have open work right now?", "Two:\n\n- **tools/backup**: #3, the nightly backup fails on large files\n- nothing in **web/shop** and **web/docs**, their tasks are finished"),
	stage(150, 3, "implementing", "The file size is kept in 32 bits; changing it to 64", 25),
	finish(131, 3, store.ResultGood, "Files of any size are backed up. The size was kept in 32 bits. The backup of last night ran again and is complete. Merged as #59."),

	start(131, "web/shop", "Move the shop to the new payment service", "move payments to the new service, keep the old one as a fallback until next week"),
	stage(129, 5, "planning", "Reading how both services report a failed payment", 150),
	plan(120, 5, 0, "compare both services", "add the new service next to the old one", "test every kind of failed payment", "switch new orders over"),
	start(118, "web/shop", "Try the new image format", "try AVIF for the product pictures, is it worth it?"),
	stage(117, 6, "analyzing", "Converting 200 pictures to compare them", 20),
	plan(106, 5, 1, "compare both services", "add the new service next to the old one", "test every kind of failed payment", "switch new orders over"),
	stage(105, 5, "implementing", "Adding the new service next to the old one", 100),
	finish(96, 6, store.ResultBad, "Not worth it now: the pictures are 18% smaller, but the build takes 11 minutes longer. Nothing was changed."),
	start(94, "web/docs", "Search does not find words with accents", "search on the docs page doesn't find words with accents, e.g. résumé"),
	stage(92, 7, "analyzing", "Trying the search with ten words from the docs", 50),
	plan(88, 7, 0, "find out why accents break the search", "make both forms match", "rebuild the index", "review and full tests", "pull request"),
	plan(75, 7, 2, "find out why accents break the search", "make both forms match", "rebuild the index", "review and full tests", "pull request"),
	start(72, "tools/backup", "Restore a single file from a backup", "I want to restore one file without unpacking the whole backup"),
	stage(70, 8, "planning", "Looking at how the archive is built", 90),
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
	plan(38, 9, 1, "find the wrong date", "use the time of the warehouse", "show it to you", "pull request"),
	start(34, "web/shop", "Upgrade the test browser", "update the browser that the tests use to the current version"),
	stage(33, 10, "waiting", "The full test run in CI takes about half an hour; it merges when the run is green.", 45),
	start(29, "web/docs", "Which pages does nobody read?", "which docs pages were not opened in the last 90 days?"),
	stage(28, 11, "analyzing", "Counting page views from the server logs", 15),
	start(26, "tools/backup", "Clean up old log files", "delete backup logs older than a month"),
	stage(25, 12, "implementing", "Writing the clean-up as a part of the nightly job", 25),
	finish(17, 11, store.ResultAnswer, "Of 64 pages, 9 were not opened in the last 90 days. Six of them describe version 1, which is no longer supported:\n\n- setup for version 1\n- moving from version 1 (3 pages)\n- old command reference (2 pages)\n\nThe other three are about printing."),
	lose(14, 12),
	plan(12, 9, 2, "find the wrong date", "use the time of the warehouse", "show it to you", "pull request"),
	stage(11, 9, "reviewing", "The date is right in all test orders", 25),
	need(9, 9, store.SourceNeed, "Orders after 18:00 now show the date of **the day after tomorrow**, because the warehouse packs until 18:00. Should the page also say why?", &first,
		"Yes, add a short line below the date (Recommended)", "No, only the right date", "Show a countdown to 18:00 instead"),
	offer(6, 7, "yes, merge it when the tests are green"),
	need(3, 5, store.SourcePermission, "Claude wants to run a command:\n\n`npm run test:payments -- --live-sandbox`\n\nRun the payment tests against the sandbox", nil,
		"Yes", "Yes, and don't ask again in this session for `npm run test:payments *`", store.AnswerNo),
	start(0, "web/docs", "Dark mode for the code examples", "code examples are too bright in dark mode"),
}
