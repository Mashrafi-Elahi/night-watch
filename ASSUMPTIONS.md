# Assumptions

Where the spec leaves room, we take the literal reading and write it down here.

1. **Several matching rules (no stop).** The most severe decision wins (DECLINE > HOLD > APPROVE). `reason_codes` holds the reasons of every matched rule in evaluation order, de-duplicated, with `NONE` dropped unless it is the only one. The default applies only when no rule matches. This is one function in `internal/rules/eval.go` (`Evaluate`).
2. **Duplicates** are compared on the whole decoded payload except `received_at`, including unknown extra fields. A duplicate of a seq that was given up gets `STALE_SEQ` whatever its payload. A duplicate of a seq that is still parked (waiting for an earlier seq) waits with it and gets the same answer.
3. **Gap timer.** A missing seq is given up `gap_timeout_ms` after the latest event that arrived behind it. This matters because the network can spread one burst out over more than 1.5 s. It is never given up later than 5 s after the first event started waiting, which keeps every answer under 8 s. Missing seqs in a chain are given up together, so the waits do not add up.
4. **We never answer 422.** A rule whose text cannot be compiled in time is skipped. On a `RULES_UPDATE`, a skipped rule instead reuses the condition of the previous ruleset's rule with the same id, with the outcome read from the new text. Compilation keeps going in the background, and the live ruleset is patched once it finishes. The expected answer to a valid ruleset is always the ACK.
5. **Validation.** Customer enums (`segment`, `age_band`) and the `rail`, `entry_mode` and `verdict` enums are validated (`INVALID_FIELD`). `seq` must be a positive integer. Counts and days must not be negative. `amount` must be a positive integer. `counterparty.first_seen` must be present and must be either null or a `YYYY-MM-DD` date. `memo` may be absent or null, otherwise it must be a string.
6. **Responses that did not reach the rule engine** (money in, frozen, insufficient funds, failed compile) leave out `facts`.
7. **Facts** contain every built-in fact or feature that an enabled rule reads, even when that rule was never reached because of an earlier stop rule. `event.*` and undefined names are left out.
8. **Hold capacity** is counted per Dhaka calendar hour of the event's `ts` (date and hour).
9. **Verdicts** move money only for an open HOLD. A FRAUD verdict on any processed TRANSFER marks its payee as `confirmed_fraud`.
