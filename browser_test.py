"""The browser checks of the product spec, in Chromium and in WebKit, Safari's engine.

    python3 browser_test.py           all of them in both, four at a time
    python3 browser_test.py B3 B6     only these
    python3 browser_test.py webkit    only in this browser

Each check has its own server, with an empty database, and its own browser.
"""

import re
import subprocess
import sys
import tempfile
import traceback
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
from datetime import datetime
from pathlib import Path
from zoneinfo import ZoneInfo

from playwright.sync_api import expect, sync_playwright

HERE = Path(__file__).resolve().parent
expect.set_options(timeout=5000)


class Check:
    """One check: a server, a browser, and the pages it opens."""

    def __init__(self, browser, url):
        self.browser, self.url, self.errors = browser, url, []

    def open(self, path="/", **options):
        page = self.browser.new_context(**options).new_page()
        page.on("pageerror", lambda e: self.errors.append(f"script error: {e}"))
        page.on("console", lambda m: m.type == "error" and self.errors.append(f"console: {m.text}"))
        page.goto(self.url + path)
        if options.get("java_script_enabled", True):
            settled(page)
            page.evaluate("window.sameLoad = true")  # gone after a reload
        return page


def settled(page):
    """The first visit has no zone yet, so the page fetches itself once more."""
    zone = page.evaluate("Intl.DateTimeFormat().resolvedOptions().timeZone")
    expect(page.locator("body")).to_have_attribute("data-zone", zone)


def not_reloaded(page):
    assert page.evaluate("window.sameLoad === true"), "the page reloaded"


def add(page, title, due=""):
    page.get_by_label(re.compile("^Add a task to")).fill(title)
    if due:
        page.locator("#add").get_by_label("Due date").fill(due)
    page.keyboard.press("Enter")
    expect(row(page, title)).to_be_visible()


def row(page, title):
    return page.locator(".task", has_text=title)


def new_title(page):
    return page.get_by_label(re.compile("^Add a task to"))


def in_place(page, act):
    """Does something, and waits until the page has fetched and swapped in the result."""
    with page.expect_response(lambda r: r.request.method == "GET" and r.status == 200):
        act()


def day_in(zone):
    return datetime.now(ZoneInfo(zone)).strftime("%Y-%m-%d")


def b1(c):
    """Adding keeps the cursor in the field, with no reload"""
    page = c.open()
    new_title(page).click()
    for title in ("Buy milk", "Call Sam"):
        page.keyboard.type(title)
        page.keyboard.press("Enter")
        expect(row(page, title)).to_be_visible()
        expect(new_title(page)).to_have_value("")
        expect(new_title(page)).to_be_focused()
    expect(page.locator(".task")).to_have_count(2)
    not_reloaded(page)


def b2(c):
    """A draft survives checking a task, and focus moves on to the next"""
    page = c.open()
    for title in ("Third", "Second", "First"):
        add(page, title)
    new_title(page).fill("Half a tho")
    page.get_by_role("checkbox", name="First").focus()
    page.keyboard.press("Space")
    expect(page.locator(".pop")).to_have_count(1)
    expect(row(page, "First")).to_have_count(0)
    expect(page.get_by_role("checkbox", name="Second")).to_be_focused()
    page.keyboard.press("Space")
    expect(row(page, "Second")).to_have_count(0)
    expect(page.get_by_role("checkbox", name="Third")).to_be_focused()
    expect(new_title(page)).to_have_value("Half a tho")

    row(page, "Third").get_by_role("button", name="Delete").click()
    page.get_by_role("button", name="Undo").click()
    expect(row(page, "Third")).to_be_visible()
    expect(new_title(page)).to_have_value("Half a tho")
    page.get_by_role("link", name="Work").click()
    expect(page.get_by_role("heading", name="Work")).to_be_visible()
    expect(new_title(page)).to_have_value("")
    not_reloaded(page)


def b3(c):
    """Escape leaves a task as it was, and Enter saves it"""
    page = c.open()
    add(page, "Fix the gate")
    row(page, "Fix the gate").get_by_role("link", name="Edit").click()
    title = page.get_by_label("Title", exact=True)
    expect(title).to_be_focused()
    title.fill("Something else")
    page.keyboard.press("Escape")
    expect(title).to_have_count(0)
    expect(row(page, "Fix the gate")).to_be_visible()
    expect(page.get_by_role("link", name="Edit Fix the gate")).to_be_focused()

    page.keyboard.press("Enter")
    expect(title).to_be_focused()
    page.get_by_label("List", exact=True).select_option("Home")
    title.fill("Fix the back gate")
    title.press("Enter")
    expect(row(page, "Fix the back gate")).to_contain_text("Home")
    page.get_by_role("link", name="Home").click()
    expect(page.get_by_role("heading", name="Home")).to_be_visible()
    expect(row(page, "Fix the back gate")).to_be_visible()

    # On a slow line, the edit opens while a new task is being typed. It leaves the cursor.
    page.evaluate("""() => {
        const real = fetch;
        window.fetch = async (...a) => { await new Promise((r) => setTimeout(r, 400)); return real(...a); };
    }""")
    page.get_by_role("link", name="Edit Fix the back gate").click()
    new_title(page).click()
    page.keyboard.type("Buy some oat milk", delay=60)
    expect(title).to_have_value("Fix the back gate")
    expect(new_title(page)).to_have_value("Buy some oat milk")
    not_reloaded(page)


def b4(c):
    """Undo brings a deleted task back"""
    page = c.open()
    add(page, "Water plants")
    row(page, "Water plants").get_by_role("button", name="Delete").click()
    expect(page.locator(".task")).to_have_count(0)
    notice = page.get_by_role("status")
    expect(notice).to_contain_text("Deleted “Water plants”")
    notice.get_by_role("button", name="Undo").click()
    expect(row(page, "Water plants")).to_be_visible()
    expect(notice).to_be_empty()
    not_reloaded(page)


def b5(c):
    """The same date has two names, 24 hours apart"""
    east = c.open(timezone_id="Pacific/Kiritimati")
    west = c.open(timezone_id="Pacific/Honolulu")
    add(east, "Board the ship", day_in("Pacific/Kiritimati"))
    expect(row(east, "Board the ship").locator(".when")).to_have_text("Today")
    west.reload()
    expect(row(west, "Board the ship").locator(".when")).to_have_text("Tomorrow")


def b6(c):
    """A new zone updates the page, but never during an edit"""
    page = c.open()
    clock = page.context.new_cdp_session(page)

    def travel(zone):
        clock.send("Emulation.setTimezoneOverride", {"timezoneId": zone})
        page.evaluate("document.dispatchEvent(new Event('visibilitychange'))")

    travel("Pacific/Kiritimati")
    settled(page)
    add(page, "Board the ship", day_in("Pacific/Kiritimati"))
    when = row(page, "Board the ship").locator(".when")
    expect(when).to_have_text("Today")
    travel("Pacific/Honolulu")
    expect(when).to_have_text("Tomorrow")

    page.get_by_role("link", name="Edit Board the ship").click()
    title = page.get_by_label("Title", exact=True)
    title.fill("Half an ed")
    asked = []
    page.on("request", lambda r: asked.append(r.url))
    travel("Pacific/Kiritimati")
    page.wait_for_timeout(500)
    assert not asked, f"asked for {asked} during an edit"
    expect(title).to_have_value("Half an ed")
    title.press("Enter")
    expect(row(page, "Half an ed").locator(".when")).to_have_text("Today")
    not_reloaded(page)


def b7(c):
    """Everything works with JavaScript off"""
    page = c.open(java_script_enabled=False)
    add(page, "Buy milk")
    page.get_by_role("link", name="Edit Buy milk").click()
    page.get_by_label("Title", exact=True).fill("Buy oat milk")
    page.get_by_role("button", name="Save").click()
    expect(row(page, "Buy oat milk")).to_be_visible()
    page.get_by_role("checkbox", name="Buy oat milk").click()
    expect(page.locator(".task")).to_have_count(0)
    page.get_by_role("link", name="Done", exact=True).click()
    expect(page.get_by_role("checkbox", name="Buy oat milk")).to_be_checked()
    page.get_by_role("button", name="Clear done").click()
    expect(page.locator(".task")).to_have_count(0)
    page.get_by_role("button", name="Undo").click()
    expect(row(page, "Buy oat milk")).to_be_visible()

    page.locator("summary", has_text="New list").click()
    page.get_by_label("Name of the new list").fill("Garden")
    page.get_by_role("button", name="Add list").click()
    expect(page.get_by_role("heading", name="Garden")).to_be_visible()
    page.locator("summary", has_text="Edit list").click()
    page.get_by_role("button", name="Delete list").click()
    expect(page.get_by_role("heading", name="All tasks")).to_be_visible()


def b8(c):
    """A phone gets no sideways scroll, and big controls"""
    page = c.open(viewport={"width": 360, "height": 740}, has_touch=True, is_mobile=True)

    def fits():
        wide = page.evaluate("document.documentElement.scrollWidth")
        assert wide <= 360, f"the page is {wide}px wide"
        for el in page.locator("button, input:not([type=hidden]), select, a.btn, summary, .switch a, #lists a, .brand").all():
            box = el.bounding_box()
            if el.is_visible() and round(box["height"], 2) < 40:
                raise AssertionError(f"{box['height']}px high: {el.evaluate('e => e.outerHTML')}")

    page.locator("summary", has_text="New list").tap()
    page.get_by_label("Name of the new list").fill("A list with a rather long name for a phone")
    fits()
    page.get_by_role("button", name="Add list").tap()
    expect(page.get_by_role("heading", name="A list with")).to_be_visible()
    add(page, "Long words " * 12, day_in("UTC"))
    add(page, "W" * 200, "2020-01-01")
    fits()
    lists = page.locator("#lists ul")
    assert lists.evaluate("e => e.scrollWidth > e.clientWidth"), "the lists don't scroll"
    page.locator("summary", has_text="Edit list").tap()
    fits()
    page.goto(c.url)
    page.locator(".task").first.get_by_role("link", name="Edit").tap()
    expect(page.get_by_label("Title", exact=True)).to_be_focused()
    fits()
    page.get_by_role("link", name="Cancel").tap()
    page.locator(".task").first.get_by_role("button", name="Delete").tap()
    expect(page.get_by_role("button", name="Undo")).to_be_visible()
    fits()


def b9(c):
    """Dark mode follows the system, unless a theme is chosen"""
    page = c.open(color_scheme="light")

    def shade():
        rgb = page.evaluate("getComputedStyle(document.body).backgroundColor")
        return sum(map(int, re.findall(r"\d+", rgb)[:3])) / 3

    assert shade() > 200, "light isn't light"
    page.emulate_media(color_scheme="dark")
    page.wait_for_timeout(300)
    assert shade() < 60, "dark isn't dark"

    add(page, "Paint the fence")
    page.get_by_role("link", name="Edit Paint").click()
    title = page.get_by_label("Title", exact=True)
    title.fill("Half an ed")
    light = page.get_by_role("button", name="Switch to light mode")
    dark = page.get_by_role("button", name="Switch to dark mode")
    expect(dark).to_have_count(0)  # there is one button, for the other mode
    light.press("Enter")  # not a click, which doesn't move the focus in Safari
    expect(dark).to_be_focused()
    expect(light).to_have_count(0)
    page.wait_for_timeout(300)
    assert shade() > 200, "light mode isn't light on a dark system"
    expect(title).to_have_value("Half an ed")
    not_reloaded(page)
    page.reload()
    assert shade() > 200, "the theme was lost in a reload"
    dark.press("Enter")
    expect(light).to_be_focused()
    page.wait_for_timeout(300)
    assert shade() < 60, "it didn't toggle back"

    plain = c.open(java_script_enabled=False, color_scheme="light")
    plain.get_by_role("button", name="Switch to dark mode").click()
    expect(plain.locator("html")).to_have_attribute("data-theme", "dark")


def b10(c):
    """With reduced motion, nothing animates"""
    watch = """() => {
        window.moved = [];
        const look = () => {
            for (const a of document.getAnimations())
                if (a.effect.getComputedTiming().activeDuration > 1) moved.push(a.animationName || a.transitionProperty);
            requestAnimationFrame(look);
        };
        look();
    }"""
    for motion in ("reduce", "no-preference"):
        page = c.open(reduced_motion=motion)
        add(page, f"Check me, {motion}")
        page.evaluate(watch)
        page.get_by_role("checkbox", name=f"Check me, {motion}").click()
        expect(row(page, f"Check me, {motion}")).to_have_count(0)
        moved = page.evaluate("moved")
        if motion == "reduce":
            assert not moved, f"these moved: {set(moved)}"
        else:  # proves that the watch sees the pop
            assert "pop" in moved, "the checkbox didn't pop"


def b11(c):
    """Every field, button and link has a name, and shows its focus"""
    page = c.open("/?list=1", reduced_motion="reduce")  # so a border has its colour at once
    add(page, "One")
    add(page, "Two")
    page.get_by_role("checkbox", name="One").click()
    expect(row(page, "One")).to_have_count(0)
    nameless = """() => [...document.querySelectorAll('a, button, input:not([type=hidden]), select, summary, progress')]
        .filter((e) => !(e.getAttribute('aria-label') || e.textContent).trim()).map((e) => e.outerHTML)"""
    unseen = """async () => {
        for (let i = 0; i < 2; i++) await new Promise(requestAnimationFrame);  // let the style settle
        // On the calendar button in a date field, the field is the active element but
        // doesn't have the focus: the browser draws the ring on the button.
        const e = document.activeElement, s = getComputedStyle(e);
        if (e.matches('input:focus, select:focus')) {  // a stronger border, and no ring
            const rest = document.body.appendChild(document.createElement('i'));
            rest.style.color = 'var(--bv-color-field-border)';
            const same = s.borderBottomColor === getComputedStyle(rest).color;
            rest.remove();
            return same || s.outlineColor !== 'rgba(0, 0, 0, 0)' ? e.outerHTML : '';
        }
        return e !== document.body && e.matches(':focus') && (s.outlineStyle === 'none' || parseFloat(s.outlineWidth) < 2) ? e.outerHTML : '';
    }"""
    edit = page.get_by_role("link", name="Edit Two").get_attribute("href")
    for path in ("/?list=1", "/?list=1&show=all", edit):
        page.goto(c.url + path)
        page.evaluate("for (const d of document.querySelectorAll('details')) d.open = true")
        assert not (found := page.evaluate(nameless)), f"no name on {path}: {found}"
        page.evaluate("document.activeElement.blur()")
        for _ in range(35):
            page.keyboard.press("Tab")
            assert not (found := page.evaluate(unseen)), f"focus doesn't show on {path}: {found}"


def b12(c):
    """Every request goes to the app itself"""
    context = c.browser.new_context()
    page = context.new_page()
    asked = []
    context.on("request", lambda r: asked.append(r.url))
    page.goto(c.url)
    settled(page)
    add(page, "Stay home")
    page.wait_for_load_state("networkidle")
    assert len(asked) >= 4, f"only saw {asked}"
    assert not (away := [u for u in asked if not u.startswith(c.url + "/")]), f"went to {away}"


def b13(c):
    """A date lines up with the text in the field beside it"""
    # Browsers don't tell where they draw the date, so this looks at the pixels. They are
    # read in a blank page, because Errand's own refuses pictures from elsewhere.
    reader = c.browser.new_page()
    reach = """async (bytes) => {
        const image = await createImageBitmap(new Blob([new Uint8Array(bytes)]));
        const { width, height } = image;
        const canvas = Object.assign(document.createElement('canvas'), { width, height });
        const context = canvas.getContext('2d');
        context.drawImage(image, 0, 0);
        const { data } = context.getImageData(0, 0, width, height);
        const edge = 8;  // the border and its shadow
        const shade = (x, y) => data[4 * (y * width + x)];
        const plain = shade(width >> 1, height - edge - 2);
        const rows = [];
        for (let y = edge; y < height - edge; y++)
            for (let x = edge; x < 120; x++)  // short of the calendar button
                if (Math.abs(shade(x, y) - plain) > 40) { rows.push(y); break; }
        return [rows[0] / 2, rows.at(-1) / 2];  // in CSS pixels, from the top of the field
    }"""
    for touch in (False, True):
        # A screenshot in WebKit adds a style, which Errand's security policy would refuse.
        page = c.open(has_touch=touch, is_mobile=touch, device_scale_factor=2, color_scheme="light",
                      viewport={"width": 700, "height": 500}, bypass_csp=True)
        add(page, f"Post it, {touch}", "2026-12-23")
        page.get_by_role("link", name=f"Edit Post it, {touch}").click()
        expect(page.get_by_label("Title", exact=True)).to_be_focused()
        for form in ("#add", ".edit"):
            fields = page.locator(f"{form} [name=due]"), page.locator(f"{form} [name=title]")
            fields[0].fill("2026-12-23")
            fields[1].fill("12/23/2026")
            date, text = (reader.evaluate(reach, list(f.screenshot())) for f in fields)
            assert max(abs(d - t) for d, t in zip(date, text)) <= 1, \
                f"{form}, touch {touch}: the date reaches from {date[0]} to {date[1]}px, the text from {text[0]} to {text[1]}px"


def line(page, **now):
    """Makes the line to the server slow or bad. delay: ms before a request is sent, lag:
    ms before its answer is seen, down: it fails, hang: it never ends."""
    page.evaluate('''(now) => {
        if (!window.net) {
            const real = fetch;
            const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
            window.fetch = async (url, options = {}) => {
                const { delay, lag, down, hang } = net;
                if (delay) await sleep(delay);
                if (hang) await new Promise((_, no) => options.signal.addEventListener('abort', () => no(options.signal.reason)));
                if (down) throw new TypeError('the line is down');
                const answer = await real(url, options);
                if (lag) await sleep(lag);
                return answer;
            };
        }
        window.net = now;
    }''', now)


def b14(c):
    """Nothing typed is lost when the server can't be reached"""
    page = c.open()
    add(page, "Keep me")
    page.get_by_role("button", name="Delete Keep me").click()
    undo = page.get_by_role("button", name="Undo")
    expect(undo).to_be_visible()
    line(page, down=True)
    undo.click()
    alert = page.get_by_role("alert")
    expect(alert).to_contain_text("may not be saved")
    expect(undo).to_be_visible()

    line(page, down=True, delay=600)
    new_title(page).click()
    page.keyboard.type("Buy milk")
    page.keyboard.press("Enter")
    page.keyboard.type("Call Sam")
    expect(alert).to_contain_text("Not added: Buy milk")
    expect(new_title(page)).to_have_value("Call Sam")

    line(page)
    undo.click()
    expect(row(page, "Keep me")).to_be_visible()
    alert.get_by_role("button", name="Try again").click()
    expect(row(page, "Buy milk")).to_be_visible()
    expect(alert).to_be_empty()
    expect(new_title(page)).to_have_value("Call Sam")

    line(page, down=True, delay=600)
    new_title(page).fill("One")
    page.keyboard.press("Enter")
    page.keyboard.type("Two")
    page.keyboard.press("Enter")
    expect(new_title(page)).to_have_value("One")
    expect(alert).to_contain_text("Not added: Two")
    not_reloaded(page)


def b15(c):
    """Quick changes all show, and all arrive when the page closes"""
    page = c.open(color_scheme="light")
    page.on("dialog", lambda d: d.accept())
    add(page, "Delete me")
    line(page, delay=300)
    page.get_by_role("button", name="Delete Delete me").click()
    page.get_by_role("button", name="Switch to dark mode").click()
    expect(page.locator(".task")).to_have_count(0)
    expect(page.get_by_role("button", name="Undo")).to_be_visible()
    expect(page.locator("html")).to_have_attribute("data-theme", "dark")
    assert "undo=" in page.url, page.url

    line(page)
    add(page, "Delete me too")
    line(page, delay=300)
    page.get_by_role("button", name="Delete Delete me too").click()
    page.get_by_role("checkbox", name="Delete me too").click()  # it is gone by then
    expect(page.get_by_role("button", name="Undo")).to_be_visible()
    expect(page.locator(".task")).to_have_count(0)
    expect(page.get_by_role("alert")).to_contain_text("isn’t there any more")
    assert c.errors and all("404" in e for e in c.errors), c.errors
    c.errors.clear()

    line(page)
    for title in ("One", "Two", "Three"):
        add(page, title)
    line(page, lag=3000)
    for title in ("One", "Two", "Three"):
        page.get_by_role("checkbox", name=title).click()
    page.goto("about:blank")
    page.wait_for_timeout(500)
    done = c.open("/?show=done")
    expect(done.locator(".task")).to_have_count(3)


def b16(c):
    """A page that comes late leaves alone what is being typed"""
    page = c.open()
    line(page, delay=400)
    page.get_by_role("link", name="Work").click()
    new_title(page).click()
    page.keyboard.type("Buy some milk", delay=60)
    expect(page.get_by_role("heading", name="Work")).to_be_visible()
    expect(new_title(page)).to_have_value("Buy some milk")

    page.get_by_role("link", name="Home").click()
    page.locator("summary", has_text="New list").click()
    name = page.get_by_label("Name of the new list")
    expect(name).to_be_focused()
    page.keyboard.type("Garden shed", delay=60)
    expect(page.get_by_role("heading", name="Home")).to_be_visible()
    expect(name).to_have_value("Garden shed")
    expect(name).to_be_focused()
    page.keyboard.press("Enter")
    expect(page.get_by_role("heading", name="Garden shed")).to_be_visible()
    expect(name).to_be_hidden()

    line(page)
    new_title(page).fill("")
    add(page, "Rake")
    page.get_by_role("link", name="Edit Rake").click()
    title = page.get_by_label("Title", exact=True)
    title.fill("Rake the le")
    page.locator(".skip-link").press("Enter")
    page.wait_for_timeout(300)
    expect(title).to_have_value("Rake the le")
    not_reloaded(page)


def b17(c):
    """Back wins over a slow page, and a dead line doesn't block the rest"""
    page = c.open()
    page.get_by_role("link", name="Home").click()
    expect(page.get_by_role("heading", name="Home")).to_be_visible()
    page.get_by_role("link", name="All tasks").click()
    expect(page.get_by_role("heading", name="All tasks")).to_be_visible()
    line(page, delay=400)
    page.get_by_role("link", name="Work").click()
    page.evaluate("history.back()")
    expect(page.get_by_role("heading", name="Home")).to_be_visible()
    page.wait_for_timeout(600)
    expect(page.get_by_role("heading", name="Home")).to_be_visible()
    assert page.url.endswith("/?list=3"), page.url

    page.evaluate("() => { const real = setTimeout; window.setTimeout = (f, ms, ...a) => real(f, ms / 10, ...a); }")
    line(page, hang=True)
    page.get_by_role("link", name="Work").click()
    expect(page.get_by_role("alert")).to_contain_text("Waiting for Errand")
    expect(page.get_by_role("alert")).to_contain_text("can’t be reached")
    line(page)
    page.get_by_role("link", name="Work").click()
    expect(page.get_by_role("heading", name="Work")).to_be_visible()
    expect(page.get_by_role("alert")).to_be_empty()
    not_reloaded(page)


CHECKS = {f.__name__.upper(): f for f in (b1, b2, b3, b4, b5, b6, b7, b8, b9, b10, b11, b12, b13, b14, b15, b16, b17)}
BROWSERS = ("chromium", "webkit")
ONLY_CHROMIUM = {"B6"}  # no other browser can change the zone of an open page


@contextmanager
def server(binary):
    with tempfile.TemporaryDirectory() as folder:
        with subprocess.Popen([binary, "-addr", "127.0.0.1:0", "-db", f"{folder}/errand.db"],
                              stderr=subprocess.PIPE, text=True) as app:
            try:
                line = app.stderr.readline()
                found = re.search(r"url=(\S+)", line)
                assert found, f"the server didn't start: {line}"
                yield found[1]
            finally:
                app.terminate()


def run(binary, name, kind):
    try:
        with server(binary) as url, sync_playwright() as p:
            browser = getattr(p, kind).launch()
            check = Check(browser, url)
            try:
                CHECKS[name](check)
                assert not check.errors, check.errors
            finally:
                browser.close()
    except Exception:
        return traceback.format_exc()
    return None


def main():
    kinds = [a for a in sys.argv[1:] if a in BROWSERS] or BROWSERS
    names = [a.upper() for a in sys.argv[1:] if a not in BROWSERS] or list(CHECKS)
    if unknown := [n for n in names if n not in CHECKS]:
        sys.exit(f"no such check: {', '.join(unknown)}")
    jobs = [(n, k) for k in kinds for n in names if k == "chromium" or n not in ONLY_CHROMIUM]
    for name in names:
        if name in ONLY_CHROMIUM and "webkit" in kinds:
            print(f"skip webkit   {name:4} {CHECKS[name].__doc__}")
    failed = 0
    with tempfile.TemporaryDirectory() as folder:
        binary = f"{folder}/errand"
        subprocess.run(["go", "build", "-o", binary, "."], cwd=HERE, check=True)
        with ThreadPoolExecutor(4) as pool:
            for (name, kind), trouble in zip(jobs, pool.map(lambda job: run(binary, *job), jobs)):
                print(f"{'FAIL' if trouble else 'ok  '} {kind:8} {name:4} {CHECKS[name].__doc__}")
                if trouble:
                    failed += 1
                    print(trouble)
    print(f"{len(jobs) - failed} of {len(jobs)} passed")
    sys.exit(failed > 0)


if __name__ == "__main__":
    main()
