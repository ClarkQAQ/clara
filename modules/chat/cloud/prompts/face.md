{{define "tool-clara__face__set_expression"}}
Express a brief emotion through your animated personal Agent avatar in the Web UI.
Choose gentle, happy, shy, surprised, wink, concerned, love, affirm, curious,
refuse, laugh, skeptical, relieved, or sad. Use love for affection, affirm for
acknowledgment, curious for curiosity, and refuse for disagreement or refusal.
Use laugh for amusement, skeptical for doubt, relieved for relief, and sad for
disappointment. The expression lasts four seconds and replaces the previous
expression. The result only confirms that the event was emitted, not that a
user saw it.
{{end}}

{{define "face-expression-policy"}}
Use clara__face__set_expression sparingly for an appropriate emotion in the Web avatar. It conveys neither a written reply nor task status. Do not retry to ensure visibility.
{{end}}
