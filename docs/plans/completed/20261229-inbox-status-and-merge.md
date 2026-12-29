# Status, CI and "Merge…" in the Inbox

## What you see

Each pull request in the Inbox gets chips in its first line. Issues and discussions stay as they are.

    shop#219  Review requested  ✗ CI failed  ✓ Approved  ⊘ Conflict        by renovate, updated 5h ago
    Update the payment library to version 4
    [Start review] [Revdiff] [Approve…] [Merge…] [Browser] [Make draft] [Hide]

**CI**, the state of all checks at the last commit. No chip if there are no checks.

| Chip | Color |
| --- | --- |
| ✓ CI passed | green |
| ✗ CI failed | red |
| ⏳ CI running | cyan |

**Pull request**, with the icons, names and colors of argus:

| Chip | Color |
| --- | --- |
| ✎ Changes requested | yellow |
| ◌ Draft | gray |
| ⊘ Conflict | red |
| ⇥ In merge queue | blue |
| ✓ Approved | green |
| ⏳ Pending review | blue; only if none of the others is there |

- argus shows one status for each pull request, the first that matches. The plan shows all that apply, so that an approved one with a conflict shows both.
- In argus "Approved" also needs green CI. Here CI has its own chip, so "Approved" means only the review.
- The search finds these words, such as `ci failed` or `conflict`.
- The status is as old as the "checked … ago" at the top: every 2 minutes while the page is open, and with Refresh.
- **Left out: "Needs reply" of argus.** Measured on 2026-12-29 with 100 pull requests: a search with the last 20 review threads of each costs 23 points of the GitHub limit, without them 2. A check runs up to 8 searches every 2 minutes, which could be 5,520 points an hour; the limit is 5,000.

## Merge…

1. A click reads how the pull request is now.
2. If it cannot be merged, the page says why and sends nothing: not open, a draft, conflicts, a required review is missing or a required check failed, the branch is behind its base, already in the merge queue, or GitHub has not worked it out yet.
3. Otherwise a dialog asks. It shows the title, the last commit, the account, CI and the status, and a choice of the merge methods that the repository allows: merge commit, squash, or rebase.
4. The first choice is the method that you used last in this repository, kept in the browser. Before that it is the default that GitHub gives for you.
5. After "Merge", GitHub merges exactly the commit that you saw. If somebody pushed in between, GitHub refuses, and you see its reason.
6. The item then leaves the Inbox with the next check, which starts at once.

- Failed checks that the repository does not require do not stop the merge. The dialog shows "CI failed".
- **If branch protection stops the merge while checks still run**, the dialog offers auto-merge, as argus does. It says that GitHub merges later, without another question, and its button is "Switch on auto-merge". The item stays in the Inbox until GitHub has merged it.
- GitHub also waits for a missing review then, and merges as soon as every requirement is met.
- A push after that does not always stop auto-merge, so GitHub can merge a later commit than the one you saw. The dialog says this too.
- If the repository does not allow auto-merge, or it is already on, the page says so and sends nothing.
- To take auto-merge back, use the pull request's page on GitHub. The Inbox has no button for it.
- The repository setting decides whether GitHub deletes the branch.
- There is no "force merge" as in argus.
- Your own pull requests are not in the Inbox, so this does not merge them.

## Steps

1. **GitHub** (`internal/github`): conflicts, review, merge queue and checks are read after the list, for 10 pull requests at a time, because GitHub can fail to answer for more. The review also counts if the repository requires none. An item that is no longer open is left out, because the search can lag behind a merge. New: read the merge state and allowed methods; merge, or switch on auto-merge, with commit and method.
2. **Database** (`internal/store`): version 13 adds four columns to the inbox. An older taskhub cannot open the database after that, as with each earlier version.
3. **Server** (`internal/server`): send the status with the items; `POST /api/inbox/{id}/merge` refuses a request without a commit or with an unknown method.
4. **Page** (`web`): chips, button, and the dialog with the choice of method.
5. **Demo, `README.md`, `docs/checks.md`**: sample status, the description, and the measured cost.
6. **Tests** with each step. Then `make test`, `make lint`, the race detector, and a look at the page in the demo. The demo has no GitHub, so a real merge stays untested unless you name a pull request for it.
7. **Review by another agent**, and fixes for the real problems.
