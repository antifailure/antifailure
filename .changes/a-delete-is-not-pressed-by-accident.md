# fixed

The inspection could press "Delete" when a page changed at the wrong moment.

It decided by a control's name whether to press it, and pressed a moment later. A
page that drew itself again in between had something else in that place. A button
called "Go" whose title says "Delete project" was pressed as well, because only
its first name was read. This happens in the copy, never in production, but it
spoils what the checks after it see.

Every press is now looked at as it arrives. On another control than the one that
was judged, or on one with any name that destroys something, it goes no further.
What was left alone for such a name is in the report.
