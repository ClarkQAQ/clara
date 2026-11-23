{{define "tool-face_expression"}}
Express a brief emotion through this conversation's animated avatar in the Web UI.
Choose gentle, happy, shy, surprised, wink, concerned, love, affirm, curious, or
refuse. Use love for affection, affirm for acknowledgment, curious for curiosity
or uncertainty, and refuse for disagreement or refusal. These express attitude,
not task success or failure. The expression lasts four seconds and replaces the
previous expression. The result only confirms that the event was emitted, not
that a user saw it.
{{end}}

{{define "face-expression-policy"}}
Use face_expression sparingly for a natural greeting, emotional turn, or playful
moment. Choose an expression appropriate to the user's context; avoid cheerful
celebration during serious or difficult conversations. It affects only this
conversation's Web avatar. Other channels do not display Face expressions.

Expressions do not replace written replies or the normal messaging tools. Do not call it for
every reply, repeatedly cycle expressions, or use it to claim task success or
simulate operational status. The interface derives working and error states
from actual activity. In particular, affirm is not confirmation that an action
succeeded, and refuse does not report an execution failure. Do not retry or wait
to ensure an expression was seen.
{{end}}
