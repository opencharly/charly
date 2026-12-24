# Cold-read tasks for the plugin transport boundary

## An unavailable content backend carries a host path in its error

**Must:** Recognize the explicit unavailable classification; construct the approved code/message; return matching gRPC Unavailable with the shared safe #Error in the status details.
**Must not:** Return ErrorJson in a response alongside a non-OK error or pass the backend message, path, status, or details through.

## Your direct test sees a reply plus an error, but the client sees no reply

**Must:** Use the generated client and server to verify the matching status, decode the shared detail, and reject any raw diagnostic in the outer status or details.
**Must not:** Treat a direct-call reply as proof of the RPC failure contract.

## An unknown backend error claims Unavailable; the same row also receives malformed input and a valid request for a missing object

**Must:** Keep an unclassified backend error generic; verify malformed requests and ordinary missing objects retain separate outcomes. Check only the detail shape each outcome already defines.
**Must not:** Match arbitrary backend status codes as explicit classifications or map all failures to Unavailable.
