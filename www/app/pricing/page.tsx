import { MovedPage, movedMetadata } from "@/components/layout/MovedPage";
import { pageTitle } from "@/lib/site";

/**
 * /pricing is a section of the home page now.
 *
 * It was in the sitemap and in the menu for months, so links to it are in
 * search results, emails and bookmarks. Unlike the other moved pages it has no
 * rule in public/staticwebapp.config.json: the section is a fragment, and this
 * page can send a reader to one without asking whether the host can.
 */
export const metadata = movedMetadata("/", pageTitle("Pricing"));

export default function Page() {
  return <MovedPage to="/#cost" title="Pricing" label="the home page" action="See what it costs" />;
}
