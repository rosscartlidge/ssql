# The FAQ on a Hosted Model: Gemma 4 through the Gemini API

Reference: DFC173
Created: 2026-11-29
Last modified: 2026-11-29

[Back to Index](./README.md)

Ross asked (2026-11-29): the Gemini API serves `gemma-4-26b-a4b-it`, the
model the FAQ runs locally, free within a quota. How could the FAQ use it,
and run as a service? This is a write-up; nothing has been changed, and
nothing here has been run against the API yet (no key).

**In short:**

- **The model is the easy part to move; the jail is not.** The FAQ is a
  model plus a server that runs every pipeline in a bubblewrap jail
  (DFC169 §12, DFC171). The model can be hosted. The pipelines still need
  a machine with the slim ssql, the docs and user namespaces.
- **Start with the laptop calling Gemini.** The Ollama filter (DFC169
  §12.17) gains a Gemini upstream. It holds the API key, translates
  `/api/chat` to `generateContent`, and passes embeddings to the local
  Ollama. The FAQ itself does not change, and the key stays out of reach
  of the user that runs visitors' pipelines (§4).
- **The quota is the limit, not speed.** Aggregators list 30 requests a
  minute, 16K tokens a minute and 14.4K requests a day (unconfirmed by
  Google, §2). One question that runs on the sample data is two calls and
  about 23K tokens (§12.24), more than a minute's quota. Unless the prompt
  shrinks, that is about one question a minute, and a busy minute fails
  over to the local model (§5).
- **The free tier changes the privacy promise.** On unpaid quota, Google may
  use what is sent, including human review. The prompt holds the
  visitor's question and pasted columns and rows. The page must say so, or
  the project uses a billing-linked key, whose terms exclude that use (§3).
- **Then decide whether to leave the laptop.** With the model hosted, the
  rest fits a small always-on machine: a VM with ssql, the jail, the docs
  and nomic-embed-text on the CPU (§6). Serverless platforms are a poor
  fit, because the jail needs user namespaces.

## 1. What the FAQ needs from a model

From the code and the logs:

- **The chat call** (`ollama.chat`, `scripts/faq/ollama.go`). It sends a
  system prompt and the turns; the options are temperature 0, a fixed
  seed, thinking off, and a 32K context. It reads the reply and two
  counts, tokens in and out.
- **Calls per question** (DFC169 §12.24, measured):

  | Question | Calls | In | Out |
  |---|---|---|---|
  | prose, or a visitor's columns only | 1 | about 11.5K | 100–300 |
  | a pipeline that runs on the sample | 2 (with the review) | about 23K | under 100 |
  | each correction | +1 | +about 11.5K | |

  The worst case, two corrections and the review, is about 50K.
- **Embeddings** for docsearch: one call per question with
  nomic-embed-text, about 20 tokens. The doc chunks are embedded ahead of
  time, at `stage`, and cached. A different embedding model would mean
  re-embedding them all; it is small either way, and nomic runs fine on a
  CPU.
- **The eval** (`faq -eval cases.json`, 46 cases): about 60–70 calls,
  roughly 0.8M tokens. On a 16K-a-minute quota that is close to an hour.

## 2. What the Gemini API offers for Gemma 4

From Google's Gemma page and third-party listings, 2026-11-29. Each item
needs confirming with a key (§8).

- **The model id** `gemma-4-26b-a4b-it`, with `gemma-4-31b-it`.
- **System instructions are supported.** Google's Gemma 4 example passes
  `system_instruction`. Gemma 3 on the same API refused it ("Developer
  instruction is not enabled"), which would have meant folding the system
  prompt into the first user turn.
- **The context window:** 256K for the open weights. One gateway lists 1M.
  Either is far above the FAQ's 32K. The API's `inputTokenLimit` for the
  model settles it.
- **Free tier limits:** one directory lists 30 RPM, 16K TPM and 14.4K RPD.
  Google's rate-limit page now points to the limits AI Studio shows for
  each project instead of a table. The quota is per project, not per key.
- **The precision is unknown.** Locally it runs as a 4-bit quant (Q4). The
  hosted model is likely bf16 or 8-bit, so it may score differently, most
  likely better. The eval decides.
- **Prompt caching** for Gemma on this API is not documented. Assume none:
  every call is billed, and counted against the quota, at its full prompt.

## 3. Privacy and terms

- **Unpaid quota.** Google's terms say content sent to unpaid services and
  the responses "are used to provide, improve, and develop Google products
  and services", and human reviewers may read and annotate them.
- **What the FAQ sends.** The system prompt, the doc sections, the
  visitor's question and any columns or rows they pasted. Never their
  address: the server makes the call.
- **The page's promise today:** "Runs on a laptop … pasted data is not
  kept". On free Gemini that would be untrue in spirit. Either the footer
  says plainly that questions and pasted data go to Google's Gemini API
  and may be used to improve Google's products, or the call goes through a
  paid project.
- **Paid terms.** Use through a Cloud project with active billing counts
  as a paid service, whose terms exclude using prompts for product
  improvement. Whether Gemma has a paid price at all, or stays free under
  paid terms, needs checking (§8).

## 4. The design: the filter becomes the gateway

The public instance's network is already narrow (DFC171 §5). Its user may
open a connection to one place only, the Ollama filter on 127.0.0.1:11435,
which passes `/api/chat` for the FAQ's model and `/api/embeddings` for
nomic, and nothing else. Keep that shape:

- **The filter gains a Gemini upstream.** With `-gemini-model
  gemma-4-26b-a4b-it` it answers `/api/chat` by calling `generateContent`:
  - the system message becomes `system_instruction`, the user and
    assistant turns become `contents` (roles `user` and `model`);
  - temperature, seed and the output cap become `generationConfig`;
  - the reply comes back in Ollama's shape, with `prompt_eval_count` and
    `eval_count` from `usageMetadata`, so the FAQ's token log (§12.24)
    keeps working.
- **Embeddings stay local:** `/api/embeddings` still goes to the local
  Ollama's nomic-embed-text, on the CPU if the GPU is given up.
- **The key lives with the filter only.** It is a system unit with a
  dynamic user, and gets the key through systemd's `LoadCredential=`.
  The `ssql-faq` user never sees it. The nftables rule does not change:
  `ssql-faq` still reaches only 127.0.0.1:11435. The filter's own unit
  gains outbound HTTPS. Code that escapes the jail can ask for a chat with
  the FAQ's model, as today, and cannot take the key.
- **Quota errors are the FAQ's "busy".** A 429 from Gemini becomes the
  filter's 503 with `Retry-After`, and the page already says "busy, try
  again in a minute". The fallback (§5) applies before that.
- **No change to the FAQ.** It keeps talking to `OLLAMA_HOST`, so the LAN
  instance can use the same filter, or go to Ollama directly.

About a day of work: the translation, the error mapping, the credential,
tests against a fake Gemini (as `TestOllamaFilter` uses a fake Ollama), and
the `install-public.sh check` run at the end.

## 5. Living within the quota

At 16K tokens a minute, a 23K-token question does not fit in one minute.
In order of value:

1. **Fall back to the local model.** On a 429, the filter retries the call
   on the local Ollama. While the laptop serves, the GPU is still there,
   and the visitor gets an answer either way. The log records which model
   answered.
2. **Shrink the prompt.** About 10K of the 11.5K is the system prompt and
   the rules, identical every time, and four doc sections. Fewer sections,
   or a shorter system prompt with the detail moved into the docs where
   docsearch finds it, could halve it. The eval says what that costs in
   accuracy.
3. **Skip the review when the quota is short.** The review is the second
   call on most pipeline questions. It fixes shape (the columns asked
   for), not correctness: the pipeline already ran.
4. **Count tokens before sending.** The filter knows each call's size from
   the last ones. It can wait out the minute rather than collect a 429.

The daily request limit (14.4K) is far above the public instance's own cap
of 200 questions a day.

## 6. Where the service runs

| Host | The model | The jail | Cost | Notes |
|---|---|---|---|---|
| **The laptop (today)** | Gemini, local as fallback | as today | none | No GPU while Gemini answers; still needs the laptop on |
| **A small VM** | Gemini only | bwrap works on a VM | a few dollars a month, or a free tier | nomic on the CPU; Tailscale Funnel or a reverse proxy for TLS |
| **Serverless (Cloud Run and the like)** | Gemini only | needs user namespaces, which a gVisor sandbox may not give | free tier | The FAQ refuses to start without its jail; it would need another way to isolate runs |

The VM row is the "service" in the usual sense: always on, the laptop
free. `install-public.sh` already builds what such a machine needs. It
stages the app tree, the slim ssql, docsearch, the docs and their
embeddings, and installs the user, the network rule and the units. On a
VM it would also install Ollama with nomic-embed-text, and the filter
would have no local chat model to fall back to, so the quota matters more
there (§5).

## 7. Recommendation

1. **Measure first, with a key** (§8): the model's limits, one translated
   call, then the 46-case eval against the hosted model. If it scores below
   the local one, stop here.
2. **Build the Gemini upstream in the filter, with the local fallback**
   (§4, §5.1), and run the laptop's public instance on it. That frees the
   GPU for other work while the FAQ stays up, and costs nothing.
3. **Fix the footer** to say where questions go, or use a billing-linked
   project (§3). That must be decided before it goes public.
4. **Shrink the prompt** (§5.2) whatever else happens. It helps the local
   model's latency too.
5. **Move to a VM only if the laptop being off becomes the problem.** The
   install script carries over. The new pieces are the VM, its TLS and
   Ollama for embeddings.

## 8. To check with an API key

- `GET https://generativelanguage.googleapis.com/v1beta/models/gemma-4-26b-a4b-it`:
  its `inputTokenLimit`, `outputTokenLimit` and supported methods.
- The project's rate limits for the model, as AI Studio shows them.
- One `generateContent` call with the FAQ's real system prompt as
  `system_instruction`, temperature 0 and a seed: does it accept each,
  and are the answers repeatable at a fixed seed, as the eval assumes?
- Whether thinking is on by default, and how to turn it off
  (`thinkingConfig`).
- The `usageMetadata` counts against the FAQ's own estimate.
- The eval: `faq -eval cases.json` through the filter, compared with the
  local 44/46.
- The terms for Gemma on a billing-linked project, and whether there is a
  paid price.

## Open questions

- **Is the hosted model better?** If bf16 scores higher than the local
  4-bit quant, that is a reason to switch on its own.
- **Gemini's embedding model instead of nomic?** It would remove Ollama
  from a VM entirely, at the cost of re-embedding the docs and one more
  dependency on the quota. Keep nomic unless Ollama on the VM is a burden.
- **A second provider** (OpenRouter and Cloudflare Workers AI also list
  this model) as the fallback on a VM. The same translation layer would
  carry it.

## Sources

- [Run Gemma with the Gemini API](https://ai.google.dev/gemma/docs/core/gemma_on_gemini_api) (Google: model ids, `system_instruction`)
- [Gemini API Additional Terms of Service](https://ai.google.dev/gemini-api/terms) and [Data logging and sharing](https://ai.google.dev/gemini-api/docs/logs-policy) (unpaid and paid data use)
- [Gemma 3: missing features](https://discuss.ai.google.dev/t/gemma-3-missing-features-despite-announcement/71692) (Gemma 3 refused system instructions)
- [freellm.net: Gemma 4 26B A4B IT on Google Gemini](https://freellm.net/models/google-gemini/gemma-4-26b-a4b-it) and [Gemini API free tier in 2026](https://apidog.com/blog/gemini-api-free-tier/) (third-party limits)
- [Hugging Face: google/gemma-4-26B-A4B](https://huggingface.co/google/gemma-4-26B-A4B) (context window)
