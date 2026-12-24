import { MetadataRoute } from 'next';

export default function robots(): MetadataRoute.Robots {
  return {
    rules: [
      {
        userAgent: '*',
        allow: '/',
        disallow: ['/master', '/api/'],
      },
    ],
    sitemap: new URL('/sitemap.xml', process.env.APP_ORIGIN || 'http://localhost:3000').href,
  };
}
