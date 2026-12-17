import { MovedPage, movedMetadata } from "@/components/layout/MovedPage";
import { pageTitle } from "@/lib/site";

export const metadata = movedMetadata("/product", pageTitle("Product"));

export default function Page() {
  return <MovedPage to="/product" title="Product" label="the product overview" action="Open the product overview" />;
}
