package keymap

// defaultConfigKDL is the default keymap text. The default file writes this
// text, and LoadDefault parses it.
const defaultConfigKDL = `// dm keybinding defaults.
// Edit this file to remap keys. A missing file uses these defaults.
// Add help "Section" after a key to move its row in the help box.

prefix "ctrl+b"
default-fold "unfold"
tab-min-width 8
tab-max-width 20
padding 0
// Set the scrollback window in lines; the pane ring budget is about 256 bytes per line, capped at 8 MiB.
history-lines 10000
glyphs "auto"
dashboard-preview 40
// The command palette shows at most this many entries before it scrolls.
palette-rows 10
// The ask float reserves at least this many interior rows. Its detail pane fills
// the rows the floor leaves, so a taller box reads more of a long preview.
ask-rows 30
// The ask float is at most this many columns wide.
ask-cols 96
// The share of the ask box's width the detail column takes.
ask-split 60

// The diff key runs this in a floating pane through sh -c, in the selected pane folder.
diff-command "hunk diff"
// Set the drop shadow the floats paint beside and under their box.
float-shadow "off"
dashboard-layout "float"
// Set the side of the dashboard preview band: under the table, or beside it on the right.
dashboard-peek "down"
// The shelf float centres over the pane area and takes this share of it.
// "pane" lays it over the focused pane instead.
shelf-layout "centered"
shelf-size 80
// The rail's shelf section follows the tree.
// "bottom" pins it to the last rows above the control row while the tree fits.
shelf-rail "follow"
// A scroll mode column takes this share of the view width, in percent.
// 100 fills the pane area with one pane; 50 shows two columns side by side.
scroll-size 100
// A command: define it here, then bind "command:<name>" to a key in a keymap.
// The run text goes through sh -c in the window's folder.
// command "tests" {
//     run "go test ./..."
// }

keymap "main" {
    "send-prefix" "prefix"
    "reload" "ctrl+r"
    "settings" ","
    "restart-server" "R" help "Session"
    "split-right" "|"
    "split-down" "-"
    "split-down-alt" "_"
    "split-left" "<"
    "split-up" "^"
    "scrollback" "["
    "copy-output" "y"
    "copy-screen" "Y"
    "copy-pane-id" "i"
    "focus-left" "h"
    "focus-down" "j"
    "focus-up" "k"
    "focus-right" "l"
    "next-pane" "n"
    "prev-pane" "p"
    "close-pane" "x"
    "close-window" "X"
    "shelve-pane" "f"
    "toggle-shelf" "F"
    "pop-pane" "G"
    "zoom-pane" "z"
    "new-window" "c"
    "next-window" "w"
    "prev-window" "W"
    "swap-next" "o" help "Layout"
    "swap-prev" "O" help "Layout"
    "next-layout" "u" help "Layout"
    "layout-picker" "L" help "Layout"
    "new-workspace" "t"
    "next-workspace" ")"
    "synchronize-panes" "S" help "Session"
    "toggle-secrets" "ctrl+g" help "Session"
    "switcher" "a"
    "pet" "T"
    "picker" "s"
    "command-palette" "K"
    "rename-workspace" "r"
    "set-project" "P"
    "toggle-rail" "b"
    "pan-left" "H" help "View"
    "pan-right" "J" help "View"
    "scroll-layout" "V" help "View"
    "message-box" "m"
    "notification-centre" "N"
    "web-url" "U"
    "toggle-ask" "A"
    "detach" "d"
    "detach-alt" "q"
    "window-1" "1"
    "window-2" "2"
    "window-3" "3"
    "window-4" "4"
    "window-5" "5"
    "window-6" "6"
    "window-7" "7"
    "window-8" "8"
    "window-9" "9"
    "window-10" "0"
    "help" "?"
    "dismiss-esc" "esc"
    "focus-up-arrow" "up"
    "focus-down-arrow" "down"
    "focus-left-arrow" "left"
    "focus-right-arrow" "right"
}

keymap "menu" {
    "down" "j"
    "down-arrow" "down"
    "up" "k"
    "up-arrow" "up"
    "pick" "enter"
    "close" "q"
    "close-esc" "esc"
    "pick-1" "1"
    "pick-2" "2"
    "pick-3" "3"
    "pick-4" "4"
    "pick-5" "5"
    "pick-6" "6"
    "pick-7" "7"
    "pick-8" "8"
    "pick-9" "9"
}

keymap "picker" {
    "down" "j"
    "down-arrow" "down"
    "up" "k"
    "up-arrow" "up"
    "pick" "enter"
    "close" "q"
    "close-s" "s"
    "close-esc" "esc"
    "close-left" "left"
    "close-right" "right"
    "pick-1" "1"
    "pick-2" "2"
    "pick-3" "3"
    "pick-4" "4"
    "pick-5" "5"
    "pick-6" "6"
    "pick-7" "7"
    "pick-8" "8"
    "pick-9" "9"
}

keymap "switcher" {
    "close" "ctrl+b"
    "close-ctrl-c" "ctrl+c"
    "close-esc" "esc"
    "pick" "enter"
    "filter" "/"
    "clear-query" "ctrl+l"
    "backspace" "backspace"
    "delete-word" "ctrl+w"
    "sort" "s"
    "preview-up" "ctrl+u"
    "preview-down" "ctrl+d"
    "preview-bigger" "+"
    "preview-smaller" "-"
    "peek" "p"
    "copy-pane-id" "i"
    "diff" "d"
    "diff-split" "D"
    "down-ctrl-n" "ctrl+n"
    "down" "j"
    "down-arrow" "down"
    "up-ctrl-p" "ctrl+p"
    "up" "k"
    "up-arrow" "up"
    "pick-1" "1"
    "pick-2" "2"
    "pick-3" "3"
    "pick-4" "4"
    "pick-5" "5"
    "pick-6" "6"
    "pick-7" "7"
    "pick-8" "8"
    "pick-9" "9"
}

keymap "layout" {
    "down" "j"
    "up" "k"
    "next-arrow" "down"
    "prev-arrow" "up"
    "pick" "enter"
    "close" "q"
    "close-esc" "esc"
    "close-prefix" "prefix"
}

keymap "scroll" {
    "search" "/"
    "next-match" "n"
    "prev-match" "N"
    "up" "k"
    "up-arrow" "up"
    "down" "j"
    "down-arrow" "down"
    "page-up" "pgup"
    "page-down" "pgdn"
    "top" "g"
    "close" "G"
    "close-q" "q"
    "close-bracket" "["
    "close-esc" "esc"
}

keymap "rename" {
    "cancel" "esc"
    "cancel-up" "up"
    "cancel-down" "down"
    "cancel-left" "left"
    "cancel-right" "right"
    "submit" "enter"
    "backspace" "backspace"
    "delete-word" "ctrl+w"
    "clear" "ctrl+u"
}

keymap "box" {
    "up" "k"
    "up-arrow" "up"
    "down" "j"
    "down-arrow" "down"
    "page-up" "pgup"
    "page-down" "pgdn"
    "top" "g"
    "bottom" "G"
    "toggle-page" "w"
    "body" "enter"
    "filter-notify" "m"
    "jump-pane" "p"
    "clear-entry" "x"
    "clear-filter" "X"
    "close" "q"
    "close-prefix" "prefix"
    "close-ctrl-c" "ctrl+c"
    "close-esc" "esc"
}

keymap "help" {
    "search" "/"
    "next-match" "n"
    "prev-match" "N"
    "up" "k"
    "up-arrow" "up"
    "down" "j"
    "down-arrow" "down"
    "page-up" "pgup"
    "page-down" "pgdn"
    "top" "g"
    "bottom" "G"
    "close" "q"
    "close-esc" "esc"
    "close-question" "?"
}
`
