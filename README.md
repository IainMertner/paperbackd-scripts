# Progress sync

paperbackd doesn't reach into Kindle, Kobo or Audible — none of them expose your
reading position to anyone. Instead it accepts progress pushed *to* it, from
wherever you actually read.

Nothing here stores a password for another service. You generate a token in
paperbackd, and the sync uses only that.

## Setup

1. paperbackd → **Settings → library → Progress sync → Generate token**
2. Copy the token. It is shown once: paperbackd keeps only a hash of it, so if
   you lose it, replace it. Treat it like a password: it can write to your
   library.
3. Set up the Kobo or Audiobookshelf as below.

## Kobo

A **Sync to paperbackd** item in the Kobo's menu sends your progress over wifi,
with no cable and no computer. It reads the Kobo's own record of how far
through each book you are, sends only those you have read on since the last
sync, and needs no Kobo account. Nothing is written to your books or library on
the Kobo.

It needs [NickelMenu](https://pgaskin.net/NickelMenu/), a free add-on that puts
your own items in the Kobo's menus. Install it first, as its page says.

1. Download `paperbackd-kobo.zip` from the
   [latest release](https://github.com/IainMertner/paperbackd-scripts/releases/latest).
2. Plug the Kobo in and unzip it into the Kobo's top folder (`KOBOeReader`),
   so that it has `.adds/paperbackd` and `.adds/nm/paperbackd`. These folders
   start with a dot, so they are hidden: on a Mac press Cmd+Shift+. in Finder
   to see them.
3. In `.adds/paperbackd`, copy `config.example.txt` to `config.txt` and paste
   your sync token into it in place of `PASTE_YOUR_TOKEN_HERE`.
4. Eject the Kobo. **Sync to paperbackd** is in the NickelMenu menu, on the
   home screen and in the reading menu.

Tap it and the Kobo connects to wifi, sends what changed, and shows what it
sent. paperbackd takes one update every few seconds, so when several books
have changed it shows the first ones and sends the rest in the background; the
next tap shows what they did.

Kobo reports a percentage rather than a page, so page numbers are approximate —
they're converted using the page count paperbackd has for the book. Books the
Kobo has as finished are not sent: finishing a book is done in paperbackd.

To update, unzip a newer release over the old one. Your `config.txt` is kept.
To remove it, delete `.adds/paperbackd` and `.adds/nm/paperbackd`.

The source is in `kobo/`, beside this README; `kobo/build.sh` makes the zip
(it needs [Go](https://go.dev/)).

## Audiobookshelf

Has a real API, so this can run unattended. It needs Python 3 and `requests`
(`pip install requests`).

```
python audiobookshelf-sync.py \
    --abs-url http://192.168.1.10:13378 \
    --abs-token ABS_API_TOKEN \
    --token PAPERBACKD_SYNC_TOKEN
```

The Audiobookshelf token is under **Settings → Users → your user → API Token**.

Keep it running, or use cron:

```
python audiobookshelf-sync.py --config ~/.abs-sync.json --watch 15
*/15 * * * * /usr/bin/python3 /path/audiobookshelf-sync.py --config ~/.abs-sync.json
```

`~/.abs-sync.json`:

```json
{
  "abs-url": "http://192.168.1.10:13378",
  "abs-token": "...",
  "token": "..."
}
```

Listening position is converted to a page using the audiobook's duration and the
book's page count, so it's a proportional estimate rather than a real page.

## The endpoint URL

The Kobo's sync and `audiobookshelf-sync.py` already point at the deployed
endpoint:

```
https://syncprogress-y6xs6qzssa-nw.a.run.app
```

If it's ever redeployed to a different region the URL changes — take the new one
from what `firebase deploy --only functions -P prod` prints, and put it in
`DEFAULT_ENDPOINT` in `audiobookshelf-sync.py` and `defaultEndpoint` in
`kobo/main.go` (or `--endpoint`, or `endpoint =` in the Kobo's `config.txt`).
Don't reconstruct it: these are 2nd-gen functions served from Cloud Run, so they
don't use the older `https://<region>-<project>.cloudfunctions.net/<name>`
pattern.

The function is deployed to `europe-west2` (London), set in
`functions/index.js`. Worth keeping that in step with wherever Firestore lives
rather than with where you are: one push is a single request but several
Firestore round trips inside the function, so proximity to the database
matters more. Check under **Firebase console → Firestore → Location**.

## Anything else

The endpoint is plain HTTP, so an iOS Shortcut, a Tasker task, or four lines of
any language will do:

```
POST <your syncProgress URL>
Authorization: Bearer YOUR_TOKEN
Content-Type: application/json

{ "title": "The Employees", "percent": 62 }
```

Identify the book in whichever way suits:

| Field | Notes |
|---|---|
| `gbid` | Hardcover slug — exact, never ambiguous |
| `title`, `author` | `author` only needed if two books share a title |

One of the two is required. There's no "whatever you're reading" fallback,
because a library can have dozens of books in progress and a push would land on
an arbitrary one.

And give the position in whichever unit you have:

| Field | Notes |
|---|---|
| `page` | Used as-is |
| `percent` | 0–100, converted using the book's page count |
| `seconds` + `totalSeconds` | Marks the book as an audiobook, stored as a percentage |
| `finished` | Optional. `true` when the device has the book as finished: it never starts a book you own |

Sending a duration is what makes something an audiobook. paperbackd stores
audiobooks as a percentage with no page count, so a listening position is never
turned into a page number — which also means it works for books that have no
page count at all.

A book that isn't in your library yet is looked up on Hardcover and added as
currently reading, with its cover and page count, exactly as if you'd added it
in the app. So starting a book on your Kobo is enough to see it here.

It has to be clearly the same book, though: the same title, give or take a
subtitle or a series, and by the author you sent, however the name is ordered or
abbreviated.
Otherwise the answer is a 404 naming the closest book, and nothing is added.
Send the author whenever you have it, and the full title.

A `gbid` that isn't in your library adds exactly that book, whatever title comes
with it. If Hardcover has no book with that `gbid`, the title is looked up as
above, and with no title the answer is a 404.

Two devices that start the same book at the same moment add it once.

A book in your library as owned and not started is started by the first push
past its beginning, as if you had pressed Start reading. A push at the very
beginning or the very end, or one sent with `"finished": true` (the device has
the book as finished),
leaves it as it is, and its answer says `"saved": false`. If you have the book twice, once read and once owned again,
a push moves the copy you read until you start the other in the app, since a
device goes on sending where your last read stopped. A push never says you own
a book.

A book you already have as private, in any edition, is added as private. Send
`"private": true` or `"private": false` to say which yourself. It only applies
to a book being added: a push never changes whether a book in your library is
private.

If your library has that title by somebody else, it is left alone, and the book
you sent is added only if Hardcover has it as a different work. If it can't tell,
the answer is a 409: send the `gbid`, or leave the author out, to mean the book
you have.

If more than one book in your library fits the title, or the closest match is
one you own but may not be the same book, nothing is changed and the answer is
a 409. Send the `gbid`, or the `author` if they differ.

Updates are limited to one every few seconds, counting those that fail. Sooner
than that is a 429 and changes nothing. The Kobo's sync and
`audiobookshelf-sync.py` wait between books.

A 401 means the token has been revoked or replaced, or its account deleted.

Finishing a book stays something you do in the app — sync moves progress, to
wherever the device says, or starts a book you own, and never marks a book
done.
