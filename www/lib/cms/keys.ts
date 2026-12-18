/** Computes a DOM path relative to a given root element. */
export function pathOf(node: any, root: any): string {
  const parts: string[] = [];
  // Duck-typing: if node has tagName it's an element, otherwise it's a text node
  // For text nodes, start from parentElement
  let element = "tagName" in node ? node : node.parentElement;
  while (element && element !== root) {
    const parent = element.parentElement;
    const siblings = parent?.children ? [...parent.children].filter((child: any) => child.tagName === element!.tagName) : [];
    parts.unshift(`${element.tagName?.toLowerCase()}${siblings.indexOf(element)}`);
    element = element.parentElement;
  }
  // Duck-typing for text nodes: check for nodeType === 3 (Node.TEXT_NODE)
  if (node.nodeType === 3 && node.parentNode?.childNodes) {
    const textIndex = [...node.parentNode.childNodes].filter((child: any) => child.nodeType === 3).indexOf(node);
    parts.push(`t${textIndex}`);
  }
  return parts.join("/");
}

/** Simple hash function for generating stable field keys. */
export function hash(value: string): string {
  let first = 2166136261;
  let second = 1831565813;
  for (let index = 0; index < value.length; index += 1) {
    first = Math.imul(first ^ value.charCodeAt(index), 16777619);
    second = Math.imul(second ^ value.charCodeAt(index), 2246822519);
  }
  return `${(first >>> 0).toString(36)}${(second >>> 0).toString(36)}`;
}

/** Builds a home page field key from a section ID and a relative path. */
export function homeFieldKey(sectionId: string, relativePath: string, kind: "text" | "image"): string {
  return `home.${sectionId}.${kind}.h${hash(relativePath)}`;
}

/** Builds an inner page field key from a page slug and an absolute path. */
export function pageFieldKey(page: string, absolutePath: string, kind: "text" | "image"): string {
  return `page.${page}.${kind}.h${hash(absolutePath)}`;
}

/** Finds the closest ancestor [data-cms-section] inside main whose id does not start with custom- or page-. */
export function findSectionRoot(element: any, root: any): any | null {
  let current = element;
  while (current && current !== root) {
    const sectionId = current.getAttribute?.("data-cms-section");
    if (sectionId && !sectionId.startsWith("custom-") && !sectionId.startsWith("page-")) return current;
    current = current.parentElement;
  }
  return null;
}