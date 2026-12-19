# Haiku monitoring history evaluation

19 December 2026

**Hold broad rollout.** Compact history saved 10.70% of input tokens and 8.83% of reported cost in 60 paired classifications. In the main comparison, a login-code screen switched from terminal-only input to a text question with suggested replies. That result passed validation. The same problem occurred with the baseline on a repeat, so the risk affects both formats. Protect terminal-only input for login and permission screens and verify it on more examples before broad rollout. Keep the existing verbatim evidence checks.

## Live Haiku results

Both formats ran on every case. The totals include all 120 calls, even when validation failed. All calls reported usage. Total input is the sum of uncached tokens, cache writes and cache reads. The CLI reports list prices. The experiment did not measure account charges.

| Metric | Baseline | Compact | Change |
| --- | ---: | ---: | ---: |
| Full prompt bytes | 2,471,837 | 1,845,322 | −25.35% |
| Median prompt bytes | 40,863 | 30,038.5 | −26.49% |
| Uncached input tokens | 124 | 122 | −1.61% |
| Cache write tokens | 701,460 | 619,294 | −11.71% |
| Cache read tokens | 235,455 | 217,371 | −7.68% |
| **Total input tokens** | **937,039** | **836,787** | **−10.70%** |
| Output tokens | 124,189 | 121,251 | −2.37% |
| **Reported cost (USD)** | **$0.204753** | **$0.186670** | **−8.83%** |
| Median latency | 12.81 s | 12.32 s | −3.80% |
| p95 latency | 17.92 s | 18.88 s | +5.40% |
| Validation failures | 3 | 2 | −1 |
| Timeouts | 0 | 0 | 0 |

Latency covers the classifier call through validation. The p95 is the 57th sorted time out of 60. Compact input used fewer tokens in 59 pairs and cost less in 48. It was faster in 28, so the results do not establish a speedup.

Two calls had extra internal CLI turns, one in each format. In the 58 pairs with matching turn counts, cache reads were identical, input tokens fell 8.85% and reported cost fell 8.26%. Cost fell in both run orders, by 9.87% with baseline first and 7.75% with compact first.

The number of historical excerpts helps explain why bytes alone predict savings poorly. The 25 cases with up to 5 excerpts used 25.47% fewer prompt bytes and 5.60% fewer input tokens. The 15 cases with 50–256 excerpts used 25.14% fewer bytes and 13.90% fewer input tokens. The experiment changed padding, timestamps and digest together.

## Decision review

Before validation, the two runs agreed on 59 of 60 states, all 60 kinds and 59 of 60 input modes. Both passed validation on 56 cases. On those, state and kind always matched. The one input-mode difference was the login screen. The saved result and fresh baseline both kept it terminal-only. The compact result offered two suggested replies. The native menu recognizer does not cover this screen.

Both runs classified the single saved error as idle. They also agreed on new classifications for the two saved unknowns, one idle and one working. The saved decisions also came from Haiku, so agreement measures consistency. There was no independent human labeling.

| Area | Findings |
| --- | --- |
| Validation | Both failed the same permission case with an empty question. Baseline also omitted a terminal question and paired an idle state with conversational choices. Compact also cited a historical line for current activity. The original-screen check rejected it. |
| Questions and options | Of 14 questions valid on both sides, 9 had identical question text. All 19 copied choices across 8 questions matched the saved wording and order, even where 3 questions were rephrased. Generated reply lists differed in all 3 jointly valid suggestion cases. One offered two replies instead of three. |
| Completions | All 12 matched each other and the saved action recommendations. Five recommended Done, three Review and four neither. |
| Work updates | The 57 valid baseline responses yielded 42 updates. The 58 valid compact responses yielded 47. Among the 56 jointly valid cases, both returned updates on 41, only baseline on 1 and only compact on 4. In the 41 shared updates, 17 cited identical evidence. Two compact-only updates were on working screens with no saved update. |
| PR links | Of 12 saved repository, number and role combinations, baseline recovered 7 and compact 9. Six were common, one appeared only with baseline and three only with compact. Both omitted two historical links. Neither added an unsupported identity or changed a role. |

Every work update and PR link in a valid response passed the original evidence checks. Among the jointly valid cases, 5 baseline and 7 compact work updates relied on history, as did 2 baseline and 3 compact PR links. A verbatim quote establishes textual support. It does not independently verify the summary or the GitHub relationship.

## Repeat checks

Eight cases had a rare state, a routing disagreement or a validation failure. Each ran twice more per format, reversing which format went first. These 32 additional calls had 470,148 cache reads out of 475,108 input tokens and are excluded from the primary comparison. They added $0.036882 in reported cost, bringing the total for all 152 calls to $0.428305. There were three baseline and two compact validation failures on the repeats, with no timeouts.

Across the original comparison and both repeats, the login-code screen produced terminal input twice and text suggestions once with baseline. Compact produced text suggestions twice and an unknown state once. The permission screen failed validation five times in six attempts because the question was empty. On the saved error screen, three responses classified it as idle, two as a question and one as an error. The compact run that initially cited history for current activity cited valid current evidence on both repeats. One repeat had an unsupported work quote, which the original evidence check dropped.

These are repeated observations of individual screens. They identify failure modes but cannot establish how often those failures occur or whether the format caused them.

## Method

The sample covered 57 sessions with 30 Claude and 30 Codex terminal screens. It included 24 working screens, 12 completions, 8 text questions with copied choices, 4 with suggested replies, 4 terminal questions, 4 idle screens, 2 unknown states, 1 permission and 1 error. Selection varied prompt size and favored distinct sessions and historical work or PR evidence. It overrepresents uncommon decisions, so production savings may differ.

The sample used successful calls recorded before 14:00 UTC on 19 December. Selection excluded correction prompts and prompts matching common secret patterns. Each pair used the exact saved prompt for baseline and the same original snapshot through the compact serializer. Instructions, task metadata and output schemas matched. Pairs ran consecutively in shuffled order, with each format first 30 times.

Both formats used Claude Code 2.1.353 with the same Haiku profile (`claude-haiku-5-5`), unchanged reasoning settings and a 30-second deadline per classification. Tools, hooks, MCP and session persistence stayed disabled. No result went to the Inbox or a terminal.

## Offline evidence replay

At 15:44 UTC the local log contained 4,383 Haiku attempts. Size and coverage measurements used 3,079 successful responses from 112 sessions, including correction prompts. Another 174 responses contained rejected decisions and 1,130 attempts had no replayable decision. The log rotates by session and day, so later runs can have different counts.

| Measure | Saved prompt | Compact prompt |
| --- | ---: | ---: |
| Median UTF-8 bytes | 40,372 | 30,469 |
| Total UTF-8 bytes | 125,399,664 | 94,789,214 |
| Valid decisions | 3,079 | 3,079 |
| Valid work quotes visible verbatim | 2,025 | 2,024 |
| Valid PR quotes visible verbatim | 112 | 112 |

Total prompt bytes fell 24.41%. The replay included instructions, task metadata and any correction suffix in both sizes. It checked the current screen, every history boundary and timestamp alignment. Saved prompts had already passed through contiguous overlap removal. No second overlap contributed to the reduction.

One valid single-line work quote ended in three spaces. Its shorter text was still a verbatim substring of the original. One rejected multiline PR quote appeared intact only after removing line padding. Validating against the prompt would have admitted that quote.

A separate offline check fed the 3,253 recorded decisions back through the classifier using a local provider stub. All 3,079 successes and 174 rejections retained their outcomes. Checks against the saved original snapshots kept exactly the same work updates and PR links. Saved prompts omit per-line timestamps, so synthetic tests cover precise evidence dating and source immutability.

A second size and coverage check after log rotation used 3,080 successful responses. It reproduced the 24.41% reduction and the same two quote differences.

To repeat the size and evidence comparison locally, run the following command. It reads original-format transcripts and prints aggregate counts. Compact transcripts lack the original padding and cannot serve as evidence references.

```sh
KAMACU_MONITOR_REPLAY="$HOME/.kamacu/llm/monitoring" \
  go test ./internal/monitor -run '^TestReplayMonitoringEfficiency$' -count=1 -v
```
