# Prints "<pane uuid>\t<r>\t<g>\t<b>" (0-255) for each iTerm pane whose tab
# colour is on. Run by entire-tail serve (serve_tabcolor.go). AppleScript can't
# read a tab colour: the tab.* colour variables come back missing.
import iterm2


async def main(conn):
    app = await iterm2.async_get_app(conn)
    for w in app.terminal_windows:
        for t in w.tabs:
            for s in t.sessions:
                p = await s.async_get_profile()
                c = p.tab_color
                if p.use_tab_color and c is not None:
                    print(f"{s.session_id}\t{c.red}\t{c.green}\t{c.blue}")


iterm2.run_until_complete(main)
