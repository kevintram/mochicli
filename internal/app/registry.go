package app

var groups = []Group{
	{Path: "decks", Abstract: "List, create and organize decks."},
	{Path: "cards", Abstract: "Read, search and write cards."},
	{Path: "cards tag", Abstract: "Manage a card's tags."},
	{Path: "cards attachments", Abstract: "Manage a card's attachments."},
	{Path: "templates", Abstract: "List, show and create card templates."},
}

var (
	deckArg  = Arg{Name: "deck", Help: "Deck id or path, such as SWE/Frontend/Web."}
	cardArg  = Arg{Name: "card-id", Help: "Card id."}
	ifHash   = Flag{Name: "if-hash", Value: "hash", Help: "Refuse the write if the card's content hash (from `cards cat --format json`) has changed. Best effort: the API has no conditional writes. Required in MCP mode."}
	content  = Flag{Name: "content", Value: "text", Help: "The text. Read from stdin when omitted."}
	escapes  = Flag{Name: "escapes", Short: "e", Help: "Interpret \\n, \\t, \\r and \\\\ in text options. Off by default so LaTeX such as \\theta stays literal."}
	force    = Flag{Name: "force", Help: "Allow removing @media/ attachment references."}
	maxAge   = Flag{Name: "max-age", Value: "duration", Help: "Sync the local cache first if it is older than this, such as 1h. Defaults to max_age in the config file."}
	allCards = Flag{Name: "all", Help: "Include trashed cards and cards in trashed decks."}
)

// commands is every leaf command. Order sets the order in help.
var commands []*Command

func init() {
	commands = []*Command{
		{
			Path: "decks list", Abstract: "List decks with their paths.",
			Flags: []Flag{
				{Name: "tree", Help: "Print the hierarchy as an indented tree."},
				{Name: "all", Help: "Include trashed decks."},
			},
			Table: deckTable, Run: decksList,
		},
		{Path: "decks show", Abstract: "Show one deck, with its card count.", Args: []Arg{deckArg}, Table: deckTable, Run: decksShow},
		{
			Path: "decks create", Abstract: "Create a deck and print its id.",
			Args:  []Arg{{Name: "name", Help: "Deck name."}},
			Flags: []Flag{{Name: "parent", Value: "deck", Help: "Parent deck id or path."}},
			Write: true, Run: decksCreate,
		},
		{
			Path: "decks rename", Abstract: "Rename a deck.",
			Args:  []Arg{deckArg, {Name: "name", Help: "New name."}},
			Write: true, Run: decksRename,
		},
		{
			Path: "decks move", Abstract: "Move a deck under another deck, or to the top level.",
			Args: []Arg{deckArg},
			Flags: []Flag{
				{Name: "parent", Value: "deck", Help: "New parent deck id or path."},
				{Name: "root", Help: "Move to the top level."},
			},
			Write: true, Run: decksMove,
		},
		{Path: "decks archive", Abstract: "Archive a deck.", Args: []Arg{deckArg}, Write: true, Run: decksArchive(true)},
		{Path: "decks unarchive", Abstract: "Unarchive a deck.", Args: []Arg{deckArg}, Write: true, Run: decksArchive(false)},
		{
			Path: "decks trash", Abstract: "Trash a deck and everything in it.",
			Discussion: `TRASH:
  Prints how many cards and subdecks are affected, counted recursively.
  Above 25 items it needs --force. The API cannot restore a trashed deck;
  restore it in the Mochi app. There is no permanent deck delete. The deck
  must be given by id or full path: no suffix or partial matches.`,
			Args:  []Arg{deckArg},
			Flags: []Flag{{Name: "force", Help: "Trash even when more than 25 items are affected."}},
			Write: true, Run: decksTrash,
		},

		{
			Path: "cards list", Abstract: "List cards in a deck, or every cached card.",
			Discussion: `SOURCE:
  With --deck, cards are fetched live from the API. Without it, every card
  comes from the local cache (see "sync").`,
			Flags: []Flag{
				{Name: "deck", Value: "deck", Help: "Deck id or path. Fetches live."},
				{Name: "recursive", Help: "With --deck, include subdecks."},
				{Name: "tag", Value: "tag", Help: "Only cards with this tag. Filtered locally."},
				allCards, maxAge,
			},
			Table: cardTable, Run: cardsList,
		},
		{
			Path: "cards search", Abstract: "Full-text search over name, content, fields and tags.",
			Discussion: `SEARCH:
  Searches the local cache: every word must match, as a prefix, ranked by
  relevance. Reports when the cache was synced on stderr. --live searches
  the API directly instead, which needs --deck because it fetches every
  card in scope.`,
			Args: []Arg{{Name: "query", Help: "Words to search for.", Variadic: true}},
			Flags: []Flag{
				{Name: "deck", Value: "deck", Help: "Only this deck and its subdecks."},
				{Name: "live", Help: "Search the API instead of the cache. Needs --deck."},
				allCards, maxAge,
			},
			Table: cardTable, Run: searchRun,
		},
		{Path: "cards show", Abstract: "Show a card's fields as a row.", Args: []Arg{cardArg}, Table: cardTable, Run: cardsShow},
		{
			Path: "cards cat", Abstract: "Print a card's raw Markdown content.",
			Discussion: `JSON:
  --format json prints {"id", "content", "fields", "hash"}. Pass the hash
  to --if-hash on a later write to detect concurrent changes.`,
			Args: []Arg{cardArg},
			Flags: []Flag{
				{Name: "field", Value: "field-id", Help: "Print one template field instead of the content."},
				{Name: "format", Value: "format", Help: "json for content, fields and hash."},
			},
			Run: cardsCat,
		},
		{
			Path: "cards create", Abstract: "Create a card and print its id, or create many with --batch.",
			Discussion: `BATCH:
  --batch reads one JSON object per line from stdin:
    {"deck": "SWE/Web", "content": "Q\n---\nA", "tags": ["x"]}
    {"deck": "<id>", "template": "<id>", "fields": {"name": "Front"}}
  "deck" defaults to --deck. The API has no batch endpoint, so cards are
  created one request at a time. Prints one row per input: index, status,
  id, error. Any failure exits 1 with code "partial". More than 25 cards
  needs --yes.`,
			Flags: []Flag{
				{Name: "deck", Value: "deck", Help: "Deck id or path. Defaults to default_deck in the config file."},
				content,
				{Name: "template", Value: "template-id", Help: "Template for a template card."},
				{Name: "field", Value: "field-id=value", Help: "A template field value.", Repeat: true},
				{Name: "tag", Value: "tag", Help: "A tag.", Repeat: true},
				{Name: "batch", Help: "Create many cards from JSON lines on stdin."},
				{Name: "yes", Help: "Confirm a batch of more than 25 cards."},
				{Name: "format", Value: "format", Help: "With --batch: tsv, csv or json."},
				escapes,
			},
			Write: true, Run: cardsCreate,
		},
		{
			Path: "cards edit", Abstract: "Edit a card by finding exact text and replacing it, inserting around it, or deleting it.",
			Discussion: `BATCHED EDITS:
  Repeat --find, each followed by one of --replace, --insert-after,
  --insert-before or --delete. Each --find pairs with the action right
  after it. Edits apply in order; if any fails, none are written.

MATCHING:
  A --find must match exactly once unless --all is given. A match may not
  cut through a {{cloze}} marker: include the whole marker, or stay inside
  its braces. An edit that removes an @media/ reference needs --force.`,
			Args: []Arg{cardArg},
			Flags: []Flag{
				{Name: "find", Value: "text", Help: "Exact text to find.", Repeat: true},
				{Name: "replace", Value: "text", Help: "Replace the match.", Repeat: true},
				{Name: "insert-after", Value: "text", Help: "Insert after the match.", Repeat: true},
				{Name: "insert-before", Value: "text", Help: "Insert before the match.", Repeat: true},
				{Name: "delete", Help: "Delete the match.", Repeat: true},
				{Name: "all", Help: "Apply to every occurrence."},
				{Name: "ignore-case", Help: "Match case-insensitively."},
				{Name: "word", Help: "Match whole words only (Unicode-aware)."},
				{Name: "field", Value: "field-id", Help: "Edit a template field instead of the content."},
				force, ifHash, escapes,
			},
			Write: true, NeedsHash: true, Run: cardsEdit,
		},
		{
			Path: "cards append", Abstract: "Append text to a card's content.",
			Args:  []Arg{cardArg},
			Flags: []Flag{content, {Name: "prepend", Help: "Insert at the start instead."}, ifHash, escapes},
			Write: true, NeedsHash: true, Run: cardsAppend,
		},
		{
			Path: "cards overwrite", Abstract: "Replace a card's content, or one template field.",
			Args:  []Arg{cardArg},
			Flags: []Flag{content, {Name: "field", Value: "field-id", Help: "Replace one template field instead."}, force, ifHash, escapes},
			Write: true, NeedsHash: true, Run: cardsOverwrite,
		},
		{
			Path: "cards move", Abstract: "Move a card to another deck.",
			Args:  []Arg{cardArg},
			Flags: []Flag{{Name: "deck", Value: "deck", Help: "Target deck id or path."}},
			Write: true, Run: func(c *Ctx) error {
				if !c.P.Has("deck") {
					return usageErr("pass --deck")
				}
				return cardsMove(c)
			},
		},
		{Path: "cards archive", Abstract: "Archive a card.", Args: []Arg{cardArg}, Write: true, Run: cardsArchive(true)},
		{Path: "cards unarchive", Abstract: "Unarchive a card.", Args: []Arg{cardArg}, Write: true, Run: cardsArchive(false)},
		{
			Path: "cards trash", Abstract: "Move a card to the trash.",
			Discussion: `TRASH:
  The API cannot trash a single card, so mochicli moves it into a trashed
  deck named "mochicli trash" and records its original deck in the write
  log. "cards restore" moves it back.`,
			Args: []Arg{cardArg}, Write: true, Run: cardsTrash,
		},
		{
			Path: "cards restore", Abstract: "Move a trashed card back to its deck.",
			Args:  []Arg{cardArg},
			Flags: []Flag{{Name: "deck", Value: "deck", Help: "Restore into this deck instead of the original."}},
			Write: true, Run: cardsRestore,
		},
		{
			Path: "cards tag add", Abstract: "Add tags to a card.",
			Args:  []Arg{cardArg, {Name: "tag", Help: "Tag, with or without #.", Variadic: true}},
			Flags: []Flag{ifHash}, Write: true, NeedsHash: true, Run: cardsTag(true),
		},
		{
			Path: "cards tag rm", Abstract: "Remove tags from a card.",
			Discussion: `TAGS:
  Only tags set on the card are removed. Inline #tags in the content are
  part of the text; edit them with "cards edit".`,
			Args:  []Arg{cardArg, {Name: "tag", Help: "Tag, with or without #.", Variadic: true}},
			Flags: []Flag{ifHash}, Write: true, NeedsHash: true, Run: cardsTag(false),
		},
		{Path: "cards attachments list", Abstract: "List the attachments a card references.", Args: []Arg{cardArg}, Table: attachmentTable, Run: attachmentsList},
		{
			Path: "cards attachments add", Abstract: "Upload an attachment from stdin and print its file name.",
			Discussion: `REFERENCING:
  Uploading does not change the content. Reference the file with
  ![](@media/<filename>), for example with "cards append".`,
			Args:  []Arg{cardArg},
			Flags: []Flag{{Name: "filename", Value: "name", Help: "File name, such as diagram.png."}},
			Write: true, Run: func(c *Ctx) error {
				if !c.P.Has("filename") {
					return usageErr("pass --filename")
				}
				return attachmentsAdd(c)
			},
		},
		{
			Path: "cards attachments rm", Abstract: "Permanently remove an attachment.",
			Args: []Arg{cardArg, {Name: "filename", Help: "Attachment file name."}},
			Flags: []Flag{
				{Name: "yes", Help: "Confirm the permanent removal."},
				{Name: "force", Help: "Remove it even though the card still references it."},
			},
			Write: true, Run: attachmentsRm,
		},

		{Path: "templates list", Abstract: "List templates and their field ids.", Table: templateTable, Run: templatesList},
		{Path: "templates show", Abstract: "Show one template.", Args: []Arg{{Name: "template-id", Help: "Template id."}}, Table: templateTable, Run: templatesShow},
		{
			Path: "templates create", Abstract: "Create a template and print its id.",
			Discussion: `CONTENT:
  Reference fields in the content as << Name >>. The API has no template
  update or delete.`,
			Args: []Arg{{Name: "name", Help: "Template name, 1 to 64 characters."}},
			Flags: []Flag{
				content,
				{Name: "field", Value: "field-id=Name", Help: "A field.", Repeat: true},
				escapes,
			},
			Write: true, Run: templatesCreate,
		},

		{
			Path: "due", Abstract: "List cards due for review.",
			Flags: []Flag{
				{Name: "deck", Value: "deck", Help: "Only this deck."},
				{Name: "date", Value: "YYYY-MM-DD", Help: "Due on this date. Default: today."},
			},
			Table: cardTable, Run: dueRun,
		},
		{
			Path: "stats", Abstract: "Review statistics per deck, from the local cache.",
			Discussion: `FIELDS:
  due counts cards whose last review's due date has passed. retention is
  remembered / reviews. avg_duration is seconds per review, over reviews
  that recorded one.`,
			Flags: []Flag{{Name: "deck", Value: "deck", Help: "Only this deck and its subdecks."}, maxAge},
			Table: statsTable, Run: statsRun,
		},
		{
			Path: "sync", Abstract: "Refresh the local cache used by search, list and stats.",
			Discussion: `SYNC:
  The API cannot list changes, so a sync fetches every deck and card. The
  new snapshot replaces the old one only when complete. Writes made with
  mochicli update the cache as they go.`,
			Table: syncTable, Run: syncRun,
		},
		{
			Path: "mcp-server", Abstract: "Serve every command as an MCP tool over stdio.",
			Discussion: `MCP:
  Each command is a tool named like cards_edit that takes {"args": [...],
  "stdin": "..."}, exactly as on the command line. Commands that print
  records default to --format json. Writes print the record they wrote.
  Writes that change card content or tags need --if-hash.`,
			Run: mcpRun,
		},
		{
			Path: "version", Abstract: "Print the version.",
			Flags: []Flag{{Name: "json", Help: "Print {\"version\", \"go\"}."}},
			Run:   versionRun,
		},
	}
}
