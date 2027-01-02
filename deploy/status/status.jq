def esc: if . == null then "" else (tostring | @html) end;

def plural($n; $one; $many): "\($n) " + (if $n == 1 then $one else $many end);

def iso: try fromdateiso8601 catch null;

# Strip the zero pad without relying on GNU strftime extensions.
def dayStamp: strftime("%b") + " " + (strftime("%d") | sub("^0"; "")) + ", " + strftime("%Y");
def stamp: dayStamp + " - " + strftime("%H:%M") + " UTC";

# A reading written before components had ids carries `name` where an id
# belongs and `ready` where `ok` belongs. Both are read here rather than
# rewritten in the data, because rewriting history to fit a new shape destroys
# the one thing a status page's history is for.
#
# `.ok // .ready` would be a bug and not a shortcut: jq's alternative operator
# treats `false` as absent, so a reading that recorded a real failure would
# fall through to the next branch and could be read as passing. has() is the
# only correct test for a boolean field.
def readingId: if has("id") and ((.id | type) == "string") and (.id | length) > 0
               then .id
               elif has("name") and ((.name | type) == "string") then .name
               else null end;
def readingOk: if has("ok") and ((.ok | type) == "boolean") then .ok
               elif has("ready") and ((.ready | type) == "boolean") then .ready
               else false end;

# Parse each timestamp once per renderer, not once per chart or target.
def readingsById:
  map(select(readingId != null) | . + {_epoch: (.checked_at | iso)})
  | group_by(readingId)
  | map({key: .[0] | readingId, value: sort_by(.checked_at)})
  | from_entries;
