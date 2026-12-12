# added

Calls to OpenAI, Azure OpenAI and Anthropic now get an answer with no setup.

The default mode for these hosts was already `mock`, but no pack shipped, so
every call failed with AF-NET-010. Two packs now ship. The OpenAI pack, which
also answers Azure OpenAI's deployment paths, covers chat completions (JSON and
streaming, with and without the usage chunk), the Responses API (JSON and its
event stream), embeddings (floats, and the base64 form the official SDKs ask
for), speech in each audio format, transcription in each response format,
images and models. The Anthropic pack covers messages (JSON and streaming),
token counting and models.

Every answer is deterministic and plainly synthetic, shaped as the provider's
public reference and official SDKs read it, and none of it echoes the prompt.
Tool calls, schema-constrained output and thinking blocks are not produced; the
limits are written in each pack.
