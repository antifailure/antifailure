import { CONTACT_EMAIL } from "@/lib/site";

export function ApplicationRemoval() {
  return (
    <>
      To ask us to delete your application sooner, email{" "}
      <a href={`mailto:${CONTACT_EMAIL}`}>{CONTACT_EMAIL}</a> with your application reference.
      If you lost it, write from the email address you applied with and tell us which role you chose.
    </>
  );
}
