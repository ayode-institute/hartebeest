# Postconditions

Work is complete only when every condition below holds.

- C1 Exactly one route is returned, as a single JSON object with no surrounding prose.
- C2 The route starts at the machine's start state and ends at a terminal state, naming only declared transitions.
- C3 Every step names an agent the machine admits for that state, and restates the evidence the state requires.
