# added

A mock pack can now answer the way real provider APIs answer.

A route can carry `when` conditions on a request body field or a query
parameter, so one path answers a streaming request with Server-Sent Events and
an ordinary one with JSON. A route can return a `text` body verbatim, or a
`body_base64` body for audio, video and images, and can set response headers
such as the `Location` of a resumable upload. A route marked `discard` accepts
an upload of any size, counts it and keeps none of it: `af net log` shows how
many bytes arrived and their media type, and nothing from the body is stored
anywhere.

A pack from the manifest now wins a tie against a shipped pack, so a corrected
or recorded pack for a host overrides the built in one.
