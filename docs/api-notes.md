# Mochi API notes

Observed behavior of `https://app.mochi.cards/api/`, checked against the live
API on 2026-12-05 with a throwaway deck. Where this differs from the
[official docs](https://mochi.cards/docs/api/), this file wins.

## Cards

- `name` cannot be set. Sending it returns `422 {"errors":{"name":["disallowed key"]}}`.
  The name is derived from the first line of `content`.
- `tags` is read-only and is the union of `manual-tags` and inline `#tags` in
  the content. Writes go to `manual-tags`, which replaces the whole list.
- `trashed?` cannot be set on a card (`422 disallowed key`), despite the docs.
  There is no soft delete for a single card. `DELETE /cards/:id` is permanent.
  - mochicli emulates trash by moving the card into a trashed holding deck
    named `mochicli trash`. Cards in a trashed deck are effectively trashed.
    The original deck id is kept in the write log so `cards restore` can move
    the card back.
- `archived?` can be set to `true` and back to `false`.
- `updated-at` is absent on a card that has never been updated. Both
  timestamps are objects: `{"date": "2026-12-05T04:13:06.036Z"}`.
- `GET /cards?deck-id=…` lists cards whose deck is trashed. Deck trash state
  must be checked separately.
- A card may be moved into a trashed deck.

## Decks

- `trashed?` accepts an ISO 8601 timestamp and trashes the deck.
- A trashed deck cannot be restored through the API. `null`, `false` and
  `{"date": null}` return `422 Must be a date`; `""` is ignored. Restore it in
  the Mochi app.
- `GET /decks` includes trashed and archived decks.
- `parent-id: null` moves a deck to the root.

## Batch create

- There is no batch endpoint, despite the docs. `POST /cards/` with a JSON
  array returns `422 {"errors":["invalid type"]}`; `{"cards": [...]}` is
  refused as a disallowed key, and `/cards/batch` does not exist.
  `cards create --batch` sends one request per card.
- Errors are sometimes a list (`{"errors": ["invalid type"]}`) rather than a
  map keyed by field.

## Other

- Three parallel GETs all returned 200, but the docs limit accounts to one
  concurrent request. mochicli serializes every call anyway.
- `GET /due/:deck-id` returns `{"cards": [...]}`.
- `GET /cards/` with no `deck-id` lists every card in the account, 100 per
  page. A full sync of about 1,000 cards takes under two seconds.
- Template fields are keyed by field id. The field id `name` is the front of
  the built-in Basic template.
