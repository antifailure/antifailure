// The application, in JavaScript, using Supabase Storage through supabase-js.
// Read the client construction: the only thing it names is the project's own
// address, the way production does. There is no storage endpoint here, no
// proxy agent and no custom fetch. The environment's resolver sends that name
// to the sidecar, which is what this probe is for.
//
// It is under testdata because it is a fixture of the suite beside it.

import { createClient } from "@supabase/supabase-js";

const PROJECT_URL = "https://af-emulatorcheck-supa.supabase.co";

// Keys shaped like Supabase's JWTs. The emulator reads the role and never
// checks the signature, so these are fake and say which role they hold.
const b64 = (value) => Buffer.from(JSON.stringify(value)).toString("base64url");
const key = (role) =>
  `${b64({ alg: "HS256", typ: "JWT" })}.${b64({ role, iss: "supabase" })}.FAKE-SIGNATURE-NOT-CHECKED`;

const options = { auth: { persistSession: false, autoRefreshToken: false } };
const service = createClient(PROJECT_URL, key("service_role"), options);
const anon = createClient(PROJECT_URL, key("anon"), options);

const results = [];
async function check(name, fn) {
  try {
    const detail = await fn();
    results.push({ name, ok: true, detail: String(detail ?? "") });
  } catch (err) {
    results.push({ name, ok: false, detail: String((err && err.message) || err) });
  }
}

const BUCKET = "af-probe";

await check("storage.createBucket", async () => {
  const { error } = await service.storage.createBucket(BUCKET, { public: false });
  if (error) throw error;
  return BUCKET;
});

await check("storage.upload and download", async () => {
  const body = new Blob(["hello supabase"], { type: "text/plain" });
  const { error: upErr } = await service.storage.from(BUCKET).upload("dir/hello.txt", body, { upsert: true });
  if (upErr) throw upErr;
  const { data, error: dlErr } = await service.storage.from(BUCKET).download("dir/hello.txt");
  if (dlErr) throw dlErr;
  const text = await data.text();
  if (text !== "hello supabase") throw new Error(`downloaded bytes differ: ${text}`);
  return text;
});

await check("storage.list", async () => {
  const { data, error } = await service.storage.from(BUCKET).list("dir");
  if (error) throw error;
  if (!data.some((item) => item.name === "hello.txt")) throw new Error("hello.txt is not listed");
  return data.map((item) => item.name).join(",");
});

await check("storage.createSignedUrl", async () => {
  const { data, error } = await service.storage.from(BUCKET).createSignedUrl("dir/hello.txt", 60);
  if (error) throw error;
  const response = await fetch(data.signedUrl);
  const text = await response.text();
  if (response.status !== 200 || text !== "hello supabase") {
    throw new Error(`signed URL answered ${response.status}: ${text}`);
  }
  return data.signedUrl.split("?")[0];
});

await check("storage.remove", async () => {
  const { data, error } = await service.storage.from(BUCKET).remove(["dir/hello.txt"]);
  if (error) throw error;
  if (data.length !== 1) throw new Error(`removed ${data.length} objects, expected 1`);
  return data.length;
});

await check("a private bucket refuses an anonymous read", async () => {
  const { error: upErr } = await service.storage.from(BUCKET).upload("private.txt", "secret", { upsert: true });
  if (upErr) throw upErr;
  const { error } = await anon.storage.from(BUCKET).download("private.txt");
  if (!error) throw new Error("an anonymous read of a private bucket succeeded");
  return error.message;
});

const failed = results.filter((r) => !r.ok);
console.log(`EMULATORCHECK_SUPABASE ${JSON.stringify(results)}`);
if (failed.length > 0) {
  console.log("EMULATORCHECK_SUPABASE_FAILED");
  process.exitCode = 1;
}
