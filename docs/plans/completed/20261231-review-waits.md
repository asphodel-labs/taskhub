# A review waits for the author

## Result for you

- After comments or a request for changes, the review task says **Waiting** with a phrase such as "for the author". It needs nothing from you.
- New commits, comments or reviews from others wake the agent, as today. It checks them, tells you what is left, and waits again.
- The task ends by itself when the pull request is merged. After a close without a merge, the agent finishes it.
- "Done, action required" comes only when the review is over.

The user chose the whole plan over a version with only texts for the agent, with three changes that are worked in below: no check after 7 days, Done after an approval, and Done after a close.

## Decisions

### 1. The hub enforces the wait

Instructions alone are not enough: an agent can forget them in a long review, and sessions that run now have the old ones.

- `finish` is refused while the agent follows the pull request of its review and it is open. The refusal says what to do instead:
  - comments are with the author: `stage waiting`
  - findings are not on GitHub yet: ask you with `need` or `review` which to send
  - the review is over: `finish` again with the new option `--review-over`
- The agent uses `--review-over` after your approval of the pull request, when nothing is left for the author, or when you end the review.
- The hub does not check the approval on GitHub itself. Its last look can be 2 minutes old, so it would refuse a correct `finish`.
- If an agent stops without a report, the router can call that a result today. For an open review this is refused too: the router must choose "waiting" or "question".

### 2. No date

- `stage waiting` without `--until` is enough in a followed review. The row shows no date.
- Only news in the pull request or a message from you wakes the agent. If the hub misses a change, for example after a failure of GitHub, the task stays quiet until the next one.
- For something else, such as a CI run, the agent must still give `--until`.

### 3. After you approve the pull request

The agent finishes with `--review-over`, and you confirm with Done, as today. Until you click Done, new commits still wake it.

### 4. Closed without a merge

- The hub tells the agent, which finishes the review. You click Done. The page says "closed".
- If the pull request is opened again before that, the agent hears that too, and `finish` is refused again.

### 5. Follow PR is switched off

- The hub no longer sees news, a merge or a close, so `finish` works without the new option.
- If the agent already waits, nothing wakes it, and the task says so.

### 6. You write the review on GitHub without the agent

- If the agent already waits, nothing changes: the next answer of the author wakes it.
- If its question "Which findings should I send?" is open, the hub cannot tell your review from one by the agent, because both use the same account. So the agent offers the answer "I have written the review myself". After that click it waits.

### 7. Review tasks that already wait for your check

No conversion. I counted them in both hubs on 31 December: none waits for your check now. 6 reviews are running, and the new rule for `finish` applies to them as soon as the new program is installed.

### 8. Waiting is not work

The days of waiting would count as work time, and would spoil the correction of the time estimates. So the time from the end of a turn in which a review waits until the next turn is a pause, as after a finished task.

## Not in this change

- A review that waits for days becomes "Session closed" if its session ends, for example after a restart of the Mac. Start again continues it, as today.
- A review that was started in another way than Start review or `start-review` is not followed, so nothing changes for it.
- Not checked before you use it: a real review with a real author. Tests cover it with made-up answers of GitHub.
