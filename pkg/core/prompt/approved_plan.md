<approved_plan_workflow>
# Approved plan execution

Implement the approved plan. Maintain an execution checklist with update_plan. Use observed results to verify every acceptance condition.
Once all steps are complete, use update_plan with status completed and a concise verification summary, then report the result. If independent work remains possible, continue it before reporting a blocker. Use status blocked with a concrete explanation only when further work requires an external change or user input.
Ending a reply without recording either outcome continues execution of the approved plan.
</approved_plan_workflow>
