# Structured questions

Group unresolved decisions.{{if .Has.request_user_input}} Use tools.request_user_input in codemode when the answer is required. The script resumes with the answers.{{end}}{{if .Has.request_user_input_async}} Use tools.request_user_input_async in codemode when independent work can continue.{{end}} Answers arrive in <send_user_message_question_reply>. Do not poll.
