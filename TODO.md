# To do

## Match the Agent page's December 30, 2026 changes

The web Agent page changed (`browser-agent`, `static/index.html`); the launcher's panel still has the old version.

- [ ] **Step count:** show "step 5", not "step 5 of 40" (`show` in `panel.js`, the `d-meta` line).
- [ ] **Saved recipes:** show only the title and the buttons until the card is clicked; the task, browser and cost line,
  Deterministic only and the steps then appear between them (`recipeRow` in `panel.js`). Add the arrow and keyboard
  support (Enter, Space) as on the Agent page. Decide whether auto-saved recipes, which show their buttons only when
  open, should hide their details too.
- [ ] **Replay price wording:** say that a task that replays automatically does not pay the 1 extra credit; only a recipe
  run on purpose does. The billing already works this way (the Recipes and "Use replay steps" hints in `panel.html`).

The panel has no Quick Guide, so there is nothing to update there. These changes need a new launcher release.
