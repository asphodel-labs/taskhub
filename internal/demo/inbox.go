package demo

import (
	"path/filepath"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// User is the GitHub account of the demo.
const User = "sam"

// inbox adds what waits for the user on GitHub, and other pull requests.
func (f *filler) inbox() error {
	item := func(ago time.Duration, project, address string, kind store.InboxKind, reason store.InboxReason, author, title string, labels ...string) store.InboxItem {
		return store.InboxItem{URL: "https://github.com/example/" + address, Kind: kind, Reason: reason, Title: title, Author: author, Bot: author == "renovate", Labels: labels,
			ProjectPath: filepath.Join(f.root, project), UpdatedAt: time.Now().Add(-ago).UnixMilli()}
	}
	draft := item(50*time.Minute, "web/shop", "shop/pull/223", store.InboxPull, store.InboxOpen, "lena", "Remember the last delivery address", "feature")
	draft.Draft = true
	own := item(4*time.Hour, "web/docs", "docs/pull/45", store.InboxPull, store.InboxOpen, User, "Explain how to export the data")
	own.Own, own.Draft = true, true
	status := func(i store.InboxItem, mergeable, review, checks string) store.InboxItem {
		i.Mergeable, i.Review, i.Checks = mergeable, review, checks
		return i
	}
	queued := status(item(2*time.Hour, "web/docs", "docs/pull/44", store.InboxPull, store.InboxOpen, "jonas", "Fix two broken links in the guide", "documentation"), "MERGEABLE", "APPROVED", "SUCCESS")
	queued.Queued = true
	return f.store.SaveInbox(f.ctx, []store.InboxItem{
		status(own, "MERGEABLE", "REVIEW_REQUIRED", "SUCCESS"),
		status(draft, "MERGEABLE", "REVIEW_REQUIRED", "PENDING"),
		queued,
		status(item(20*time.Minute, "web/shop", "shop/pull/221", store.InboxPull, store.InboxReview, "mira", "Show the delivery date in the cart", "feature", "area/checkout"), "MERGEABLE", "REVIEW_REQUIRED", "SUCCESS"),
		item(3*time.Hour, "web/shop", "shop/issues/198", store.InboxIssue, store.InboxAssigned, "jonas", "The search forgets the filter after going back", "bug", "area/search"),
		status(item(5*time.Hour, "web/shop", "shop/pull/219", store.InboxPull, store.InboxReview, "renovate", "Update the payment library to version 4", "dependencies", "area/checkout"), "CONFLICTING", "APPROVED", "FAILURE"),
		item(26*time.Hour, "web/docs", "docs/discussions/40", store.InboxDiscussion, store.InboxMentioned, "lena", "Should the guide cover the old API?", "question"),
	}, "")
}
