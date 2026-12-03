# telliebot

A Discord bot that picks something random to watch (anime, a movie, or a show) based on how
you're feeling. Named after Ellie. 🐾

## Usage

```
/pick mood:<mood> type:<type> min_rating:<rating> length:<length> era:<era>
```

Every option is optional. Every pick has a 🔄 **Reroll** button that picks again with the same
settings.

`/help` shows a short guide to every command, only to you, and says which list your commands are
using.

| Option       | Choices                                         | Default       |
|--------------|-------------------------------------------------|---------------|
| `mood`       | See below                                       | Surprise me   |
| `type`       | Anything, Anime, Movie, Show                    | Anything      |
| `min_rating` | 6+, 7+, 7.5+, 8+, 8.5+ (out of 10)              | 6.5+          |
| `length`     | Short, Medium, Long                             | Any           |
| `era`        | Classic (before 2000), 2000s, 2010s, Recent (last 3 years) | Any |

`length` means something different for each type:

| Length | Movies      | Anime      | Shows (per episode) |
|--------|-------------|------------|---------------------|
| Short  | ≤100 min    | ≤13 eps    | ≤30 min             |
| Medium | 101–140 min | 14–26 eps  | 31–50 min           |
| Long   | 141+ min    | 27+ eps    | 51+ min             |

Shows filter by episode runtime because TMDB can't filter by number of seasons.

### Buttons

Every pick has these buttons:

| Button      | What it does                                                                 |
|-------------|------------------------------------------------------------------------------|
| 🔄 Reroll   | Pick again with the same settings                                            |
| 👁️ Seen it  | Never suggest this title again in this server, then pick a new one. The person who clicked gets a private **Undo** |
| ⭐ Save     | Add it to the server's shared watchlist                                      |
| ✨ More like this | Swap in a random recommendation for this title. Keeps your `min_rating` and skips seen titles, but ignores mood, length, and era. 🔄 Reroll goes back to your original settings |
| ▶️ Trailer  | Open the trailer (when one is known)                                         |

### Voting

Can't decide? `/vote` posts a few random picks and lets everyone vote:

```
/vote count:<2-5> timer:<timer> [same options as /pick]
```

- `count` defaults to 3. `timer` can be 30 seconds, 1, 2 (default), 5, or 10 minutes, or **No timer** (someone clicks 🏁 **End vote**). Timed votes show a live countdown
- One vote each. Click another option to switch, or the same one again to take your vote back
- The winner gets the full card with 👁️ Seen it, ⭐ Save, and ▶️ Trailer. Ties are broken at random. If nobody votes, the bot picks at random
- Runners-up get their own ⭐ Save buttons, for another night
- `from:watchlist` votes between titles you've already saved
- Votes live in memory, so restarting the bot ends any open vote

### Watchlist

The seen list and watchlist are **shared by everyone in a server**. In DMs, they're personal.

- `/watchlist [type]` shows the 25 newest saved titles, with a dropdown to remove them
- `/pick from:watchlist [type]` picks a random title from the watchlist (mood and filters are ignored)
- Marking a saved title as seen also removes it from the watchlist

### Search

`/search title:` looks up any show, movie, or anime by name. Suggestions appear as you type
(after 3 characters), labelled with the year, type, and whether it's still airing. Picking one
posts its card with the usual 👁️ Seen it, ⭐ Save, ✨ More like this, and ▶️ Trailer buttons, plus
🔔 Follow for series that are still airing.

Searches are cached for 10 minutes. Because AniList allows about 30 requests a minute, anime
search is capped at 15 a minute; past that, suggestions come from TMDB and the watchlist until the
minute is up.

### New-episode notifications

Follow a show or anime that's still airing to get pinged when new episodes come out.

- Picks of ongoing series get a 🔔 **Follow new episodes** button. `/follow title:` follows any
  show or anime (type to search, or pick from the watchlist), and `/unfollow title:` stops it
- Each person follows for themselves. In a server, one message goes to the notification channel
  and pings everyone following that title. In DMs, the bot DMs you
- Episodes that come out at the same time are sent together: one DM with a card for each episode
  you follow, and one channel message with all the cards that mentions each person once
- `/notify-me how:` lets each person choose, per list, to get a **DM**, a **channel ping**, or
  **both**. Servers default to the channel and groups to DMs. On its own, `/notify-me` shows your
  setting for every list. Follow confirmations in a server also have a 📬 **DM me instead** button
- Choosing DMs sends a test DM first. If the bot can't DM you, nothing changes and you're told how
  to allow DMs from server members. If DMs stop working later, you're pinged in the server's
  channel instead, and told the next time you use the bot. With no channel set, followers get DMs
- `/following` shows what you follow, soonest next episode first, with a menu to unfollow any of
  them. Only you see it
- `/schedule` shows the coming week's episodes for everything followed in the server (or DM)
- `/notifications [channel] [timezone]` shows or changes where pings go and the time zone. It's
  limited to people with **Manage Server** by default. Until a channel is set, the channel of the
  first 🔔 Follow is used, if the bot can post there. Setting a channel checks the bot has **View
  Channel**, **Send Messages** and **Embed Links** in it
- If the channel is deleted or the bot loses permission to post there, alerts go out by DM instead
  until it's fixed. `/notifications` shows what's wrong, and the server gets one public warning
  (pinging no one) the next time anyone uses the bot there
- Anime come from AniList with exact air times (the Japanese broadcast, so streaming can be a
  little later). Shows come from TMDB, which only knows the date and only the next episode, so
  they're announced at noon in the chosen time zone (UTC by default)
- Schedules are re-checked every 6 hours. When a title finishes airing, it's unfollowed
  everywhere with a note. If the bot was down when an episode aired, it's announced on restart
  for up to 6 hours, then skipped

Moods: Surprise me, Cozy, Funny, Hype, Emotional, Romantic, Spooky, Mind-bending, Epic
adventure, Tense. The genre mapping for each lives in [`internal/mood/mood.go`](internal/mood/mood.go).

| Type   | Source                                   | Needs a key?          |
|--------|------------------------------------------|-----------------------|
| Anime  | [AniList](https://anilist.co)            | No                    |
| Movie  | [TMDB](https://www.themoviedb.org)       | Yes, `TMDB_API_KEY`   |
| Show   | [TMDB](https://www.themoviedb.org)       | Yes, `TMDB_API_KEY`   |

Movies and shows only appear in `/pick` once `TMDB_API_KEY` is set.

Movie and Show picks skip anime (Japanese animation), since **Anime** already covers it, and
other animation is kept. Show picks also skip kids', news, reality, soap, and talk shows.

### Groups

A group is a set of people who watch together, like a family or friends spread across servers.
Each group has its own watchlist, seen list, and followed shows, and works in any server the bot
is in and in DMs.

**Using a group's list**

- `/group use group:` makes a group your **active list**, everywhere. `/pick`, `/vote`,
  `/watchlist`, `/follow`, `/unfollow`, `/following`, `/schedule`, `/search`, and `/notify-me` then
  use it. Choose "This
  server's list" (or "Your own list" in DMs) to go back
- Those commands also take a `list:` option, to use another list just once
- Cards show which group they're for in the footer, and their buttons keep acting on that group's
  list whoever clicks them. People outside the group get a private "you're not in that group"
- New-episode pings for a group go to each follower by DM. If an admin gives the group a channel,
  members can choose to be pinged there instead (or as well) with `/notify-me list:`. Members who
  aren't in that channel's server keep getting DMs

**Managing groups**

- `/group create name:` makes a group, with you as the owner
- `/group invite user:` posts an invite with **Join** and **Decline** buttons that only that person
  can use. Leave out `user` to get a code instead, for people elsewhere: it works 10 times, and
  they join with `/group join code:`. Invites expire after 24 hours
- `/group members`, `/group list`, `/group leave`
- Admins can `/group kick` members and change `/group settings`: whether any member can invite,
  the group's time zone, and its notification channel (`channel:`, set from the server it's in, or
  `no_channel:True` to remove it). The owner can also make admins with `/group role`, `/group rename`,
  `/group transfer` ownership, and `/group delete` the group (and its lists) after confirming
- Limits: 50 members per group, 10 groups per person, 20 open invites per group

## Setup

1. Create an application in the [Discord Developer Portal](https://discord.com/developers/applications).
   Under **Bot**, reset and copy the token.
2. Invite the bot. Under **OAuth2 → URL Generator**, select the `bot` and
   `applications.commands` scopes, then open the generated URL.
3. Get the compose file and the example settings. You don't need a copy of the repo:

   ```sh
   mkdir telliebot && cd telliebot
   curl -fsSLO https://raw.githubusercontent.com/elliepup/telliebot/main/compose.yaml
   curl -fsSL -o .env https://raw.githubusercontent.com/elliepup/telliebot/main/.env.example
   ```

   Then fill in `.env`. Set `GUILD_ID` to your server's ID while developing so command changes
   show up instantly.

## Running

```sh
docker compose up -d
docker compose logs -f
```

This runs the published image from `ghcr.io/elliepup/telliebot`, built for amd64 and arm64 (so a
Raspberry Pi works too). The first log line says which version is running. The database lives in
the `telliebot_telliebot-data` volume, so it survives upgrades.

With plain Docker:

```sh
docker run -d --name telliebot --env-file .env --restart unless-stopped \
  -v telliebot_telliebot-data:/data ghcr.io/elliepup/telliebot:1
```

### Upgrading

Take a backup first (see below), then:

```sh
docker compose pull && docker compose up -d
docker image prune -f   # remove the old image
```

Which tag to use, in `compose.yaml`:

| Tag       | Gets                                                                      |
|-----------|---------------------------------------------------------------------------|
| `:1`      | Every 1.x release: new features and fixes, never a breaking change. Recommended |
| `:1.2.0`  | Exactly that version, until you change it                                 |
| `:latest` | The newest release, including a future breaking 2.0                       |
| `:edge`   | The newest commit on `main`, unreleased. For trying changes early         |

Releases and what changed in each are on the
[releases page](https://github.com/elliepup/telliebot/releases) and in `CHANGELOG.md`.

**Rolling back:** database migrations only go forward. Going back to an older image after an
upgrade usually works, since older versions ignore tables and columns they don't know, but it
isn't guaranteed. Restoring the backup you took before upgrading always works.

### Backups

The bot can back up its own database once a day. It's off unless you set `BACKUP_DIR`, so if you
already back up the whole machine you can leave it off.

- Each day after `BACKUP_HOUR` (UTC, default 3), it writes `telliebot-YYYY-MM-DD.db` to
  `BACKUP_DIR`, using SQLite's `VACUUM INTO`, which is safe while the bot runs. Each copy is checked
  before it's kept
- It keeps the newest `BACKUP_KEEP` (default 7) and deletes older ones, only after a new backup
  succeeds. It skips a backup rather than fill the disk
- Failures are logged as errors, and a warning is logged when the newest backup is over 2 days old

With Docker Compose, mount a folder on the host so backups survive the volume being removed. The
container runs as user 65532, so give it the folder first:

```sh
mkdir -p backups && sudo chown 65532:65532 backups
```

Then uncomment the backups line in `compose.yaml`, set `BACKUP_DIR=/backups` in `.env`, and
restart. The bot won't start if it can't write to `BACKUP_DIR`, so a wrong setting shows up right
away. Copying backups off the machine (rsync, a cloud bucket) is up to you.

To restore, stop the bot, replace the database with a backup, and start it again. Remove the
`-wal` and `-shm` files too: they belong to the old database. Migrations bring an older backup up to
date.

```sh
docker compose stop telliebot
docker run --rm -v telliebot_telliebot-data:/data -v "$PWD/backups":/backups alpine sh -c \
  'rm -f /data/telliebot.db-wal /data/telliebot.db-shm && cp /backups/telliebot-2026-12-01.db /data/telliebot.db && chown 65532:65532 /data/telliebot.db'
docker compose start telliebot
```

(Compose prefixes the volume name with the project name. Check it with `docker volume ls`.)

### Building it yourself

From a copy of the repo, `compose.dev.yaml` builds the image instead of pulling it. It uses the same
volume, so the data is shared:

```sh
docker compose -f compose.dev.yaml up -d --build
```

Or without Docker:

```sh
go run ./cmd/telliebot
```

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for the branch and commit message rules.
