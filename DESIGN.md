# Clara Cloud Web Design Guide

Give the conversation most of the space on a chat page. Set ordinary assistant replies directly on the page background. In settings, align labels and values and use thin rules between rows. Give an element its own surface when the user can type into it, choose from it, or confirm an action.

The four dark-mode ChatGPT screenshots are the visual reference for proportions and contrast. Build with Clara’s theme variables, user preferences, and existing components. Control names in this guide are English translations of the UI labels. The motion section documents current interactions and defines timings for new overlays.

## Color, type, and spacing

| Role | Dark-mode reference | Use in Clara |
| --- | --- | --- |
| Navigation rail and page | The rail is nearly black. The sidebar and main area share `#0E0E0E`. | Use `--chrome` for the rail and `--base` for the sidebar and main area. A single thin rule separates the sidebar from the main area. |
| Composer, menus, and selected rows | The composer and popover are about `#212121`. The selected row is about `#272727`. | Use `--panel` for the composer and menus, `--raised` for hovered or selected navigation rows, and `--hover` for other lightweight actions. Use `--control` for the active option in the composer menu. |
| Text and borders | Body text is about `#EDEDED`, timestamps `#AEAEAE`, and dividers `#313131`. | Use `--foreground` for headings and body text, `--text-secondary` for descriptions, and `--muted` for timestamps, group labels, and secondary icons. Use `--line` between rows and `--edge` to define a control’s outline. |
| Primary actions and user messages | The send button is bright rose. User bubbles are a darker shade of the same hue. | Give the primary action a solid fill in the current `--accent` color. Reuse the ordinary message component’s color mix for user bubbles. Give destructive actions a danger color and a verb that names the consequence, such as “Delete.” |

Clara’s default dark theme uses `#101010` for the page, `#EDEDED` for text, and `#9D527A` for the accent. Surface, text, and border colors respond to the user’s contrast setting. Use the variables directly so the hierarchy carries through light mode, system mode, and custom accents. [Theme preferences](web/src/preferences.tsx)

- **Typography.** Use the system sans-serif stack with its Chinese fallbacks. Interface text, message text, and code use `--interface-size` (14px), `--content-size` (15px), and `--code-size` (12px) by default. Set ordinary message line height to 1.6. Page titles and greetings are about 1.5 times the interface size. Give group headings medium weight and distinguish descriptions through color and spacing. Let long Chinese descriptions wrap naturally and follow each reading surface’s wrapping rules for code. [Typography and appearance styles](web/src/appearance.css)
- **Spacing.** Choose gaps of 4, 8, 12, 16, 24, or 32px. Keep an icon close to its label and a heading close to its first row. Leave more space between settings groups. Navigation rows are typically 36px tall. A setting with a description starts around 58px and grows as the text wraps.
- **Shape.** Use a corner radius of about 8px for navigation rows, 12–16px for standard menus, and 22px for the wide menu beside the composer. Compact composers and short buttons use a pill shape. The send button is circular. A thin border and a light shadow can lift a popover above the page.
- **Icons and states.** Use `lucide-react` outline icons, typically 16–20px. Size the hit area separately so it can grow on touch screens. Give icon-only buttons an accessible name and show a clear 2px focus ring on keyboard focus. Use position, an icon, or text to communicate selection, switch state, and errors.

## Page layouts

| Page | Layout |
| --- | --- |
| Chat home | Arrange the desktop navigation rail, resizable sidebar, and main area from left to right. Center the greeting and composer on the same axis **within the main area**. Recalculate that center from the remaining space when a right panel opens. Keep Clara’s avatar. Place available quick actions near the composer with short verb labels and simple icons. |
| Ordinary conversation | Keep the title in the top bar. Align assistant text, tool summaries, and the bottom composer to the left edge of the reading column. Align user bubbles to its right edge and let short messages fit their contents. Keep tool status near its reply, with details that expand on demand. Place actions such as Copy directly below the reply. The resident Clara chat keeps its own avatar and bubbles on both sides. |
| Account settings | Leave space between the page title and the first group. Put the field name and optional description on the left. Align the current value and edit action on the right. Run a 1px divider across the reading column. Give destructive actions their own group with space above it. |
| Personalization and other settings | Use group names users recognize, such as “Memory” or “Permissions.” Put switches on the right. For a fixed set of choices, show the current value. Use a verb such as “Manage” when an item opens a management view. Prefer rows separated by rules on new settings pages. Match neighboring rows when adding a setting to an existing bordered group. |

In the screenshots, the chat column is about 768px wide and the settings content is about 728px wide. Clara’s chat content and composer share `--content`, which defaults to 770px and honors the full-width conversation preference. Use the existing `.settings-content` container and padding for settings. The desktop rail uses `--rail` (48px). The resizable sidebar uses `--side` (224px by default). Knowledge spaces, editors, and admin tables can use a wider work area while keeping the same navigation, selection styles, and text hierarchy. [App layout](web/src/style.css) · [Sidebar sizing](web/src/sidebar-resize.tsx)

Place destinations such as Home and Knowledge Spaces at the top of the rail and the account menu at the bottom. Keep the sidebar title and frequent actions such as Search at the top while long lists scroll independently. In chat navigation, use small labels and spacing to group pinned items, projects, and recent conversations. Truncate long titles to one line. Highlight the entire current row and expose its actions on keyboard focus. [Conversation sidebar](web/src/sidebar-conversations.tsx)

## Composers, menus, and dialogs

- **Choose the composer for the conversation.** The ordinary home and conversation views use a two-row composer with a minimum height of 112px. Text sits above the add, model, and send controls. Resident Clara and temporary chats use a single-row pill about 50px high. When text wraps, give it a row of its own. Attachments and quotes sit above it. Once the input reaches its height limit, scroll the text internally and keep Send visible. [Composer styles](web/src/composer.css) · [Adaptive layout](web/src/composer-layout.ts)
- **Anchor the menu to the composer.** Add content (`+`) opens the general action list. With access to knowledge sources, typing `@` at the start of the input or after whitespace opens the Wiki reference list. Both menus match the composer width with a gap of about 5px. Open above or below according to the visible space. Scroll long lists inside the menu. Each row contains an icon, a name, and a secondary description. Highlight the full active row. [Composer actions](web/src/composer-actions.tsx)
- **Match focus behavior to the control.** Keep focus in the text field while suggestions are open. Use `aria-activedescendant` to identify the active option. The Up and Down arrow keys move through options, Enter selects, and Escape returns to the draft. During Chinese input method composition, let the input method handle Enter. Sidebar action menus move focus into their items, and Escape closes one level at a time. Give modal dialogs a title and a close action, then return focus to the trigger on dismissal. For a destructive confirmation, focus Cancel first. [Sidebar menu](web/src/sidebar-menu.tsx) · [Dialog and ConfirmAction](web/src/dialog.tsx)
- **Reuse existing controls.** Use `TooltipButton` for icon buttons with hints, `Switch` for boolean settings, `ChipSelect` for multiple selections, and `AsyncSelect` for a searchable single selection backed by a remote source. Show a status such as “Saving…” while a request is pending. On failure, preserve the input and provide a way to retry. [Tooltips](web/src/tooltip.tsx) · [Form controls](web/src/form-controls.tsx) · [Searchable selects](web/src/dropdown.tsx)

## Motion and scrolling

A transition should show which element changed. Input, focus, selection, and cancellation respond immediately. Animate the control the user touched, the text that arrived, or the panel that opened. Keep surrounding text and actions in place.

| Existing interaction | Trigger, transition, and end state | With reduced motion |
| --- | --- | --- |
| Icon tooltip | After 340ms of pointer hover, fade in over 120ms with `ease-out`. Keyboard focus triggers the tooltip immediately. Dismiss on pointer leave, blur, or Escape. Touch users can operate the named button directly. | Keep the trigger timing and show the tooltip immediately once triggered. |
| Settings switch | On click or Space, update the checked state. Move the thumb 14px to its new position over 150ms with `ease`. | Move the thumb immediately and expose the checked state. |
| Tool details | Rotate the disclosure arrow 90°. Expand the content height over 180ms with `ease` and change opacity over 150ms with `ease`. Reverse on collapse. | Switch directly between expanded and collapsed. |
| Incoming reply | Fade only new text in an ordinary reply from 0.35 to 1 opacity over 150ms with `ease-out`. A live message in the resident Clara chat fades in from 3px below over 190ms with `ease-out`. Display history immediately. | Show all text received so far immediately. |
| Thinking status | Sweep a highlight across the status text in a repeating 1.9s linear cycle while waiting. When the operation finishes, replace the highlight with the result or elapsed time. | Use static text for the waiting and completed states. |
| Following an ordinary conversation | When following the latest message, scroll to new content over 220ms with cubic ease-out. Position immediately on first load. Pause as soon as the user scrolls up. Resume when they use “Jump to latest” or scroll to the bottom. | Move directly to the latest content while following. Scrolling up still pauses following. |

If the user is reading older messages, let new output accumulate below. When loading earlier history in an ordinary conversation, keep the first visible message at the same position. The resident Clara chat follows new messages immediately while near the bottom. In CSS, read `data-reduced-motion` on the root element. In JavaScript, read `usePreferences().reducedMotion`. Both reflect the user’s System, On, or Off preference. [Message and tool motion](web/src/agent-timeline.css) · [Scroll behavior](web/src/chat-scroll.ts) · [Incremental text playback](web/src/reply-playback.ts)

Use these timings for **new overlays** in Clara. Make the overlay interactive as it starts opening. If the user reverses direction mid-transition, continue from the current position. Release the backdrop and its event handlers when dismissal finishes.

| Overlay | Enter | Exit | With reduced motion |
| --- | --- | --- | --- |
| Anchored menu | Fade in and travel 4px from the trigger toward the final position over 140ms with `ease-out`. | Fade out in place over 100ms with `ease-in`. Restore focus according to how the menu opened. | Show or dismiss immediately. |
| Mobile navigation drawer | Slide in from the navigation edge over 180ms with `ease-out`. Fade the backdrop in at the same time. | Slide back toward that edge over 150ms with `ease-in` as the backdrop fades out. | Show or dismiss the drawer and backdrop together. |
| Modal dialog | Fade in from 4px below over 160ms with `ease-out`. Keep the page behind it stationary. | Fade the panel and backdrop out over 120ms with `ease-in`. | Show the dialog with its initial focus immediately. Restore focus immediately on dismissal. |

## Narrow screens and interaction checks

At widths of 760px or less, put the rail and sidebar in the same drawer and give the main area the full screen width. Size the composer and overlays against the visible viewport using `--visible-height` and safe-area insets. With the on-screen keyboard open, the input line, active option, and Send button should remain visible. Make inline editing and overflow actions reachable by touch and by Tab. Let settings descriptions wrap. If a table or code line must retain its width, contain horizontal scrolling within that region. [Mobile layout](web/src/style.css) · [Viewport and input handling](web/src/main.tsx)

After a UI change, check Chromium and Firefox at 1440×900 (desktop) and 390×844 (mobile). Check borders, focus indicators, and text in light mode, with a custom accent, and at a larger font size. For changes to input or the conversation timeline, also run through the two scenarios below. [Build and test instructions](AGENTS.md) · [Browser verification](web/verify.mjs)

1. **On-screen keyboard and tool selection.** On a phone, write a draft, keep the keyboard open, and tap Add content. Check that the menu matches the composer width, the active option stays visible, and tapping an option performs its action. With a hardware keyboard, use the Up and Down arrow keys and Enter to choose an option. Reopen the menu, dismiss it with Escape, and keep editing the original draft. During Chinese text composition, Enter should confirm the candidate character. A shorter browser viewport exercises menu placement. Use a phone to check the keyboard actually opening and closing. [Composer checks](web/verify-composer.mjs)
2. **Streaming replies and reading position.** Start a long reply in an ordinary conversation that includes tool details. While it streams, scroll up, expand a tool, and pick a visible line of text. That line should stay in place as more text arrives. Use “Jump to latest” to resume following. Repeat with reduced motion enabled. New text and scroll position should update immediately, and tool details should remain operable. [Reply and scrolling checks](web/verify-replies.mjs)
