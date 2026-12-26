# Ghi chú cho bản phát hành kế tiếp — mỗi dòng bắt đầu bằng "- "
- **API Tokens — check your scripts:** notification channels (`/api/notify…`) and the activity log (`/api/audit`) now need a Token with **full** access. A `read` or `update` Token gets 403. It could read webhook addresses and other details that let someone send messages in your name.
- The webhook address, ntfy topic, Signal numbers and Apprise key are hidden like the other notification secrets. Leave the field empty when editing to keep the saved value.
- When a notification cannot be sent, the saved error and the activity log no longer contain the address or any key of the channel. Lines written by an older version stay in the activity log. If a channel failed before this update and someone else could read that log, change its Token or key.
- While one app updates in the background, other apps still open so you can read their changelog. Only starting another update is blocked until that one finishes.
- Background updates stay smooth on iPhone: the progress animation still runs while you are looking at it, and no longer redraws the whole screen when it is tucked into the pill.
- The success check on the update ring is a full circle again. It is no longer clipped, and on a light background it has a white edge instead of a dark slash.
- The dotted orbit and its moving dot around the update ring are fully drawn, not cut off at the edge.
- The orbit stays outside the progress ring for the whole update, instead of drifting inward near the end.
- The inner and outer update orbits spin on the same center as the progress ring again.
- The sort button icon no longer joins its top line to the arrow.

