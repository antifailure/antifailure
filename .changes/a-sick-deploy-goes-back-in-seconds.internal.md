# fixed

The way back to the previous build had only ever run against a pretend Azure.
Run against a real one, on an app made for the purpose, it moved traffic back
both times it was asked, and it showed two faults the pretend one could not.

A build that was ready on its own address and sick on the public one stayed in
front of people for more than four minutes, because the check that decides had
the patience of one waiting for a cold start. Ten "not ready" answers in a row
now end it, and on the same drill people saw the sick build for 36 seconds.
Traffic that is still arriving from the previous build is waited for as before.

And a moment without a network was called permanent. az lost its connection
while it was waiting for a shift that had already landed, and the deploy said
that waiting would not help. The same answer during a rollback would have left
the unhealthy build serving after one try. It is tried again now, and so is a
write Azure turns away because the last one has not finished.
