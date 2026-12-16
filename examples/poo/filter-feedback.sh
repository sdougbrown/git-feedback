#!/bin/sh
record=$(cat) || exit 1
if decision=$(printf '%s\n' "$record" | jq -r --arg login "${1-}" --arg marker "${2-}" '
  def agent_comment:
    (.author | ascii_downcase) == ($login | ascii_downcase) and
    (.body | startswith($marker) or startswith("`" + $marker + "`"));

  def agent_event:
    if .object_kind == "comment" and
       (.kind == "initial_observation" or .kind == "revision") then agent_comment
    else false end;

  ($login != "" and $marker != "") and
  (.data | .has_more == false and .truncated == false and
   (.events | type == "array" and length > 0 and all(.[]; agent_event)))
' 2>/dev/null) && [ "$decision" = true ]; then
  exit 0
fi
printf '%s\n' "$record"
