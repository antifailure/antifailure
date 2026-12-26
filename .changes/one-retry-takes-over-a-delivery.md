# fixed

Two retries of one abandoned GitHub delivery could both run it.

When the control plane stops while it handles a delivery, a later retry takes the delivery over after two minutes. Two retries that arrived together could both take it over, and the work was done twice. Now one takes it over and the other is told to come back.
