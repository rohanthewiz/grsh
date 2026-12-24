// Changed for grsh: see internal/readline/README.md.

package keymap

import "github.com/rohanthewiz/grsh/internal/readline/inputrc"

var unescape = inputrc.Unescape

// emacsKeys are the default keymaps in Emacs mode.
var emacsKeys = map[string]inputrc.Bind{
	unescape(`\C-D`): {Action: "end-of-file"},
	// NOTE: \C-h is deliberately NOT overridden here. Many terminals send ^H
	// for Backspace, and the GNU default (inputrc DefaultBinds) binds \C-h to
	// backward-delete-char. Binding it to backward-kill-word made Backspace
	// delete a whole word on those terminals; leaving it unset restores the
	// standard char-delete behaviour.
	unescape(`\C-N`):     {Action: "down-line-or-history"},
	unescape(`\C-P`):     {Action: "up-line-or-history"},
	unescape(`\C-x\C-b`): {Action: "vi-match"},
	unescape(`\C-x\C-e`): {Action: "edit-command-line"},
	unescape(`\C-x\C-n`): {Action: "infer-next-history"},
	unescape(`\C-x\C-o`): {Action: "overwrite-mode"},
	unescape(`\C-Xr`):    {Action: "reverse-search-history"},
	unescape(`\C-Xs`):    {Action: "forward-search-history"},
	unescape(`\C-Xu`):    {Action: "undo"},
	unescape(`\M-\C-^`):  {Action: "copy-prev-word"},
	unescape(`\M-'`):     {Action: "quote-line"},
	unescape(`\M-<`):     {Action: "beginning-of-buffer-or-history"},
	unescape(`\M->`):     {Action: "end-of-buffer-or-history"},
	unescape(`\M-c`):     {Action: "capitalize-word"},
	unescape(`\M-d`):     {Action: "kill-word"},
	unescape(`\M-m`):     {Action: "copy-prev-shell-word"},
	unescape(`\M-n`):     {Action: "history-search-forward"},
	unescape(`\M-p`):     {Action: "history-search-backward"},
	unescape(`\M-u`):     {Action: "up-case-word"},
	unescape(`\M-w`):     {Action: "kill-region"},
	unescape(`\M-|`):     {Action: "vi-goto-column"},

	// Delete, and Home and End as terminals send them in their ~ forms: VT220
	// style (1~, 4~: tmux, screen, the Linux console) and rxvt (7~, 8~). The
	// GNU defaults bind none of them, and bash gets them from terminfo, which
	// this library does not read. Unbound, they did nothing (N-096). The
	// ESC[H and ESC[F forms are bound in the defaults already.
	unescape(`\e[3~`): {Action: "delete-char"},
	unescape(`\e[1~`): {Action: "beginning-of-line"},
	unescape(`\e[7~`): {Action: "beginning-of-line"},
	unescape(`\e[4~`): {Action: "end-of-line"},
	unescape(`\e[8~`): {Action: "end-of-line"},
}
