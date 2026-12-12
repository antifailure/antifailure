// A negative lookahead catch-all: every path except the listed ones goes
// through the middleware, so no static prefix can say which pages need sign in.
export function middleware(request) {
  return NextResponse.next();
}

export const config = {
  matcher: ['/((?!api|_next/static|_next/image|favicon.ico).*)'],
};
