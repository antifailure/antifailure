// A single matcher given as a string rather than an array.
export function middleware(request) {
  return NextResponse.next();
}

export const config = {
  matcher: '/settings/:path*',
};
