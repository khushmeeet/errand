# Errand: product spec

Dec 22, 2026 · @Khushmeet Singh

## Summary

Errand is a todo app for one person: everyday things to do, sorted into lists, with optional due dates. It is one Go binary and one SQLite file. A first version is built, and this spec describes how it behaves.

**Goals**

- Adding a task takes one line and Enter.
- What is overdue or due today is at the top, by the clock of the device you are holding.
- Nothing is lost to a wrong click: deleting is quick, and so is undoing it.
- It runs for years with little care: no services to connect, no build step for the front end, no web fonts or CDN.

**Left out on purpose**

- Accounts, sharing and sign-in
- Repeating tasks, reminders and notifications
- Priorities, tags, subtasks, notes and attachments
- Search
- Project tickets, which belong in Docket

## Behaviour

Each rule has a number, and the tests refer to it.

### Tasks

| Rule | What happens |
| --- | --- |
| T1 | A task has a title, one list and, if wanted, a due date. |
| T2 | A title can’t be empty. Extra spaces are removed. The form stops at 500 characters, and the server refuses more than 2,000 bytes. |
| T3 | A task added in a list goes in that list. Added in All tasks, it goes in the first list, and the field says which. |
| T4 | Adding from the Done view switches to Open, so the new task is in sight. |
| T5 | Editing happens in the row: title, list and due date. Escape or Cancel leaves the task as it was. |
| T6 | Checking a task marks it done and records when. Unchecking opens it again with its due date intact. |
| T7 | Open tasks come first, soonest due at the top. Those with no date follow, newest first. Done tasks come last, latest first. |

### Lists and views

| Rule | What happens |
| --- | --- |
| L1 | A new database starts with three lists: Personal, Work and Home. |
| L2 | Lists can be added and renamed. A new list opens as soon as it is made. |
| L3 | Only a list with no tasks, open or done, can be deleted, and never the last one. |
| L4 | Each list shows its number of open tasks. All tasks shows the total. |
| L5 | Open, Done and All choose what is shown. Open is the default. |
| L6 | The list and the view are part of the address, so a reload or a bookmark returns to the same place. |
| L7 | The heading shows how many tasks are open and done, with a progress bar. |

### Deleting and undoing

| Rule | What happens |
| --- | --- |
| U1 | Deleting asks nothing first. A notice names the task and offers Undo until the next action. |
| U2 | Clear done deletes the done tasks in the current list, or in every list from All tasks. One Undo brings them all back. |
| U3 | Deleted tasks stay in the file for at least 24 hours. The first start after that removes them for good. |

```text
        +--------+      check      +--------+
        |  Open  | --------------> |  Done  |
        |        | <-------------- |        |
        +--------+     uncheck     +--------+
          |    ^                     |    ^
   delete |    | undo      delete or |    | undo
          |    |          Clear done |    |
          v    |                     v    |
        +-----------------------------------+
        |              Deleted              |
        |  hidden; only Undo brings it back |
        +-----------------------------------+
                          |
                          | next app start, once
                          | 24 hours have passed
                          v
                 +-----------------+
                 |  Gone for good  |
                 +-----------------+
```

### Dates and time zones

| Rule | What happens |
| --- | --- |
| D1 | A due date is a calendar date with no time. It never shifts between time zones. |
| D2 | Labels such as Today follow the browser’s time zone, not the server’s. |
| D3 | The page checks the zone and the day when it loads and when its tab is shown again. If either changed, it updates itself, but never during an edit. |
| D4 | With no zone from the browser, or one the server doesn’t know, the server’s own zone is used. |

| Date | Due label | Done label |
| --- | --- | --- |
| 7 or more days ago | Overdue · Dec 15 | Done Dec 15 |
| 2 to 6 days ago | Overdue · Sun | Done Sun |
| Yesterday | Overdue · yesterday | Done yesterday |
| Today | Today | Done today |
| Tomorrow | Tomorrow |  |
| In 2 to 6 days | Fri |  |
| In 7 or more days | Dec 29 |  |

A date in another year shows the year too: Jan 5, 2027.

## Interface

There is one page: a header, the lists on the left and the tasks on the right. It uses bevel 0.7.0 and its rule that only things you can press have depth.

| Part | Where the style comes from |
| --- | --- |
| Buttons, fields, colours, shadows, dark mode | `bevel-0.7.0.css`, unchanged |
| Lists in the sidebar | `app.css` |
| Open / Done / All switch | `app.css` |
| Checkbox with its pop | `app.css` |
| 6 px progress bar | `app.css` |
| Undo notice | `app.css`, in bevel’s info colours |

| Rule | What happens |
| --- | --- |
| I1 | Actions update the page in place, with no reload and no lost scroll position. |
| I2 | After adding, the cursor stays in the field, ready for the next task. |
| I3 | Text half typed in the add field survives checking, editing, deleting and undoing. Opening another list clears it. |
| I4 | Checking a task in Open pops the checkbox before the row leaves. Keyboard focus moves to the next task. |
| I5 | Below 640 px wide, the lists become a row that scrolls sideways. The page itself never does. |
| I6 | On a touch screen, buttons, fields and checkboxes are 40 px high. |
| I7 | Dark mode follows the system. |
| I8 | With reduced motion set, nothing animates. |
| I9 | Every action works with JavaScript off, as a plain form or link. |
| I10 | Every field and icon button has a name for screen readers, and keyboard focus is always visible. |

## Technical design

The server renders whole pages of HTML. A small script fetches the next page and swaps it in, so there is no JSON API and no second copy of the logic in the browser.

| Piece | Choice |
| --- | --- |
| Language | Go 1.27, standard library for HTTP and templates |
| Storage | SQLite through `modernc.org/sqlite`, the only direct dependency. It is pure Go, so no C compiler is needed. |
| Front end | One template, 8 KB of `app.css`, 4 KB of `app.js`, and bevel at 62 KB |
| Delivery | One static binary, 14 MB, with every file embedded |
| Memory | About 11 MB on Linux after start |

### Data

| Table | Column | Meaning |
| --- | --- | --- |
| `lists` | `id`, `name` | The colour dot comes from the id: six colours, then round again |
| `tasks` | `id`, `list_id`, `title` | The task and its list |
| `tasks` | `due` | `2026-12-23`, or empty |
| `tasks` | `created_at` | Unix seconds |
| `tasks` | `done_at` | Unix seconds, 0 while open |
| `tasks` | `deleted_at` | Unix nanoseconds, 0 unless deleted. Tasks deleted together share one value, which is what Undo uses. |

The schema version is kept in SQLite’s `user_version`. It is 1 now, and a later change adds a step that runs at start.

### Routes

| Route | Form fields | Does |
| --- | --- | --- |
| `GET /` |  | Shows the page. The address may carry `list`, `show`, `edit` and `undo`. |
| `POST /tasks` | `title`, `due` | Adds a task |
| `POST /tasks/{id}` | `title`, `due`, `list_id` | Saves an edit |
| `POST /tasks/{id}/done` | `done` = 1 or 0 | Checks or unchecks |
| `POST /tasks/{id}/delete` |  | Deletes |
| `POST /tasks/clear` |  | Clears done |
| `POST /undo` | `at` | Restores what was deleted at that moment |
| `POST /lists` | `name` | Adds a list |
| `POST /lists/{id}` | `name` | Renames it |
| `POST /lists/{id}/delete` |  | Deletes it, if empty |
| `GET /healthz` |  | 200 when the database answers |

Every post answers with a redirect to the page the person was on. Bad input gets 400, a missing task or list 404, and a fault 500 with the detail in the log only.

### Security

| Rule | What happens |
| --- | --- |
| S1 | There is no sign-in. The app listens on `127.0.0.1` unless told otherwise, and belongs on localhost or a private network such as Tailscale. |
| S2 | Posts sent from another site are refused with 403. |
| S3 | Titles and names are escaped, so markup in them shows as text. |
| S4 | Nothing is loaded from, or sent to, any other host. |

### Running it

```sh
./errand -addr 127.0.0.1:8080 -db /path/to/errand.db
```

- The database file is made on the first start.
- On SIGTERM the app finishes open requests, for up to 5 seconds, then stops.
- To back up while it runs, use `sqlite3 errand.db ".backup copy.db"`. A plain copy can miss recent changes, which sit in `errand.db-wal`.
- To upgrade, replace the binary and restart.

## Tests

All 14 Go tests and all 12 browser checks passed on Dec 22, 2026. The Go tests cover 82% of statements. The browser checks ran in Chromium only.

```sh
go test ./...

pip install playwright && playwright install chromium
python3 browser_test.py
```

### Go tests

These send real requests to the app with an empty database and a fixed clock: 9 pm on Tuesday, Dec 22, in California, when it is already Wednesday in UTC.

| Test | Expected result | Rules |
| --- | --- | --- |
| `TestTaskLifecycle` | Add, edit, move to another list, check and uncheck all work. The due date survives, and markup in a title shows as text. | T1, T2, T5, T6, L6, S3 |
| `TestAddGoesWhereYouAre` | From All tasks, a task goes in the first list. From Done, the view switches to Open. A 2,001-byte title gets 400. | T2, T3, T4 |
| `TestOrderAndLabels` | Overdue, today, later, next year, then undated | T7, D2 |
| `TestLists` | Add, rename and delete work. Deleting a list with tasks, or the last list, gets 400. | L1, L2, L3 |
| `TestUnknownList` | Viewing or renaming a list that isn’t there gets 404. A blank name gets 400. | L2 |
| `TestDeleteAndUndo` | The notice names the task, and Undo restores it. Clearing two done tasks says “Deleted 2 tasks”. | U1, U2 |
| `TestUndoBringsBackAllCleared` | One Undo restores both cleared tasks, still done | U2, L7 |
| `TestClearDoneStaysInItsList` | Done tasks in other lists are untouched | U2 |
| `TestDeletedGoAfterADay` | After a restart, a task deleted 25 hours ago is gone and one deleted 23 hours ago is not | U3 |
| `TestLabels` | Each label from 30 days ago to 14 days ahead is right, and a clock change doesn’t shift the count | D1, D2 |
| `TestBrowserZone` | One due date reads Tomorrow in California and Today in India. A bad or missing zone uses the server’s. | D2, D4 |
| `TestBadRequests` | A blank title or a bad date gets 400, an unknown task 404, and a post from another site 403 | T2, S2 |
| `TestStatic` | Every file the page links to loads, and `/healthz` answers 200 | S4 |
| `TestReopenKeepsData` | Tasks are still there after a restart | T1 |

### Browser checks

Each check gets its own server and empty database, and fails on any script error in the page.

| Check | Steps | Expected result | Rules |
| --- | --- | --- | --- |
| B1 | Type a title and press Enter, twice | Both tasks appear, the field is empty and focused, and the page never reloads | I1, I2 |
| B2 | Half type a new task, then check another with Space | The draft is still there, and focus is on the next task | I3, I4 |
| B3 | Edit, press Escape, then edit again and press Enter | Escape changes nothing. Enter saves the title and the list. | T5 |
| B4 | Delete a task, then press Undo | The task returns and the notice goes, with no reload | U1, I1 |
| B5 | Open one task in two browsers whose zones are 24 hours apart | Today in one, Tomorrow in the other | D2 |
| B6 | Change the zone while the page is open, then return to its tab | The label updates. During an edit, nothing changes and the text is kept. | D3 |
| B7 | With JavaScript off: add, edit, check, clear, undo | All work | I9 |
| B8 | Open at 360 px wide with long titles, then edit one | No sideways scroll, and controls are at least 40 px high | I5, I6 |
| B9 | Set the system to light, then dark | The page follows | I7 |
| B10 | Ask for reduced motion, then check a task | Nothing animates | I8 |
| B11 | Look at every field, button and link | Each has a name | I10 |
| B12 | Load the page and record its requests | All go to the app itself | S4 |

### To check by hand

These have not been done yet.

- [ ] Safari on a Mac: add, edit, check, delete and undo
- [ ] An iPhone: the date field, the sideways list row and tapping the checkboxes
- [ ] VoiceOver: checking a task and hearing the Undo notice
- [ ] On the real server: stop, replace the binary, start, and find the tasks still there
- [ ] Restore from a backup copy

## Open questions

- [ ] **Should the Work list go?** Docket is for project tickets, so a Work list here could split the same tasks between two apps.
- [ ] **Should an edit survive other actions?** Checking or deleting a different task while editing closes the edit and loses what was typed. Saving the edit first would fix it.
- [ ] **How should hearth pass the address and the database path?** The app takes `-addr` and `-db` today. If hearth settles on a port and a storage folder, the defaults should match.
