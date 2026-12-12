import { NextResponse, type NextRequest } from "next/server";

// The matcher lists the paths that need a session. Each form below is one the
// Next.js documentation shows: a named parameter with a wildcard, a regular
// expression group, and a plain path.
export function middleware(request: NextRequest) {
  return NextResponse.next();
}

export const config = {
  matcher: ['/dashboard/:path*', "/account/(.*)", '/admin'],
};
