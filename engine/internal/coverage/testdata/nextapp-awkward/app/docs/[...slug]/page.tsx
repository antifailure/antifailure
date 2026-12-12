export default function Docs({ params }) {
  return <main>{params.slug.join("/")}</main>
}
