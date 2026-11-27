import { redirect } from "next/navigation";

export default function AdminIndexPage() {
  // Next.js 会自动追加 basePath，服务端重定向不能再次手工拼接 /admin。
  redirect("/dashboard");
}
