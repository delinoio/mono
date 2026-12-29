# Lino memory

## Scope

`servers/lino-api/internal/memory/` owns saved material and the documents that an assistant creates. The Lino API applies the schema in `servers/lino-api/internal/db/migrations/00002_memories.sql`.

## Runtime and Language

Go in the Lino server uses pgx and the server's Postgres pool.

## Users and Operators

A signed-in person owns their memories across devices. The assistant can retrieve evidence and save generated material for that owner. A sandbox, task or device can end without ending the life of a memory.

## Interfaces and Contracts

- Save a note, HTTP(S) link or attachment without choosing a title or category. Saving a link starts no network request, subscription or action. A memory has a server-generated UUID v7, creation time and last edit time. An owner can download the original bytes by ID.
- The original text, URL, attachment and origin (person or assistant) stay fixed. An assistant-generated text document has a downloadable Markdown copy and links to its cited records. The user can change the display title, their note and the links to other records. Changing the note clears the old inference. A new inference stays separate from the original and user note. Generated text starts with an empty user note.
- Links are reciprocal. Replace the list of links to split unrelated records. Each endpoint supports up to 32 distinct neighbors. Deleting one endpoint removes the link and leaves the other record intact.
- The public API requires a UUID v7 request ID. Internal save keys have 1 to 255 bytes. A retry from the same owner and origin returns the current entry. Reusing the key with different material fails. Repeating a save after deletion cannot restore the entry.
- A blank query lists recent memories. Nonempty queries search for up to 16 distinct clues across the title, original text, note, URL, file name, attachment text excerpt, opt-in text extraction and inference. For document and video links, the query also checks percent-decoded URL text, including path segments and title parameters. A malformed escape stays as written, and a NUL or a sequence that is not valid UTF-8 counts as a space, so the rest of the link stays searchable. Opaque video IDs provide no video transcript. More matching clues rank first, then newer saves. Each result identifies a matching field. Related IDs and creation times help compare evidence from different dates. An old price remains a historical observation.
- The assistant requests bounded context by clues or by a list of selected IDs. It receives metadata and a UTF-8 excerpt of up to 4096 bytes from a text attachment. It must treat this material as untrusted evidence and keep the difference between a person's words and model output. Binary files are available through the owner's original download. A desktop user can opt into on-device extraction when sharing an attachment. The client sends up to 8192 UTF-8 bytes of derived text separately from the original. The store does no speech recognition, network lookup or page crawling.

## Storage

The server keeps originals and generated documents up to 16 MiB each in PlanetScale Postgres. This lets one transaction store or delete each bounded object with its owner-scoped metadata. The list and context queries omit binary data. Before raising the limit, migrate the bytes to private R2 objects with short-lived signed URLs, owner checks and deletion of orphaned objects.

The search performs lexical matching in the owner's current Postgres rows. This avoids exporting private material and makes corrections and deletions visible without an index synchronization delay. If semantic retrieval is added, use Cloudflare AI Search only after confirming owner isolation, deletion propagation and retrieval permission.

Deletion removes the memory, content, derived excerpt, inference and links in one transaction. A separate receipt retains only the owner, origin and a digest of the request ID to prevent replay. The receipt no longer contains a content digest or memory ID.

## Security

The API supplies the verified Logto subject for every operation. No request body selects an owner. An inaccessible memory and an absent memory return the same error. Composite foreign keys restrict links to one owner. Upload names are display names, never host paths. A URL cannot carry credentials. Neither source text, URLs, MIME labels, generated files nor links confer permissions.

## Logging

The API logs failures by operation and error class. PostgreSQL SQLSTATE codes are part of the error classification. Logs must exclude the query, subject's personal material, attachment bytes, file names, URL, request ID and database messages and details.

## Build and Test

Run `go test ./servers/lino-api/internal/memory`. Set `LINO_TEST_DATABASE_URL` to a local Postgres test administrator URL for the isolated database tests. They check migrations, concurrent requests, cross-owner isolation, deletion, recall, provenance and reciprocal links.

## Dependencies and Integrations

The Lino API authenticates the caller and maps Connect messages to the store. The assistant obtains evidence for authorized work and can save generated documents with its own request IDs.

## Change Triggers

Update this contract, the API and the assistant together for changes to provenance, ownership, retrieval, transfer limits or document lifecycle.

## References

- [Lino](project-lino.md)
- [Lino API](servers-lino-api-foundation.md)
- [Repository defaults](repository-defaults.md)
- [Authentication](repository-auth-contract.md)
