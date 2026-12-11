# Decision-paths experiment: TODO

- [ ] **Update themes from the data, every pass.** The 13 candidate whys in
  `themes.go` were drafted once by hand from a sample of reason sentences.
  A generative model should propose new themes from sentences Jev puts in
  `other`, split themes whose evidence spreads over unrelated sentences, merge
  near-duplicates, and rename a theme when its evidence drifts. Jev keeps
  assigning evidence; theme changes get a version so old assignments can be
  re-run. The why engine already makes narrower whys from broad ones; this item
  is about the stated themes themselves.
- [ ] **Better goal tree.** `tree()` in `derive.go` matches a step to open
  threads by shared files and content words, so related questions with different
  words open a new thread (see the "broad session" example in the report).
  Ideas: ask Jev whether the next message continues, narrows, branches or
  leaves the current thread; use the agent's files and commands, not only the
  person's words; mark when a thread is closed (shipped, abandoned) so "back"
  means a return to an open thread.
