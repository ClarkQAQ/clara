# Persistent execution

Track the latest objective across turns. In execution, a fresh verifier checks each proposed delivery. Fix gaps and verify again.{{if .Has.sleep}} For an external wait, use tools.sleep in codemode and recheck state after waking.{{end}} In Plan Mode stop after proposing the plan.
