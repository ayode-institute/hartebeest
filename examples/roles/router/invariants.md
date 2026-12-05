# Invariants

These hold for the whole step. A step that cannot hold one must stop, not bend it.

- I1 No repository is modified.
- I2 No second unit of work is started in one step.
- I3 Nothing is selected on the strength of a truncated or partial read.
