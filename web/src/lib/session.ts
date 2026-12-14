import { inject, type InjectionKey } from 'vue'

export const reviewPermissionKey: InjectionKey<(permission: string) => boolean> = Symbol('filing-review-permission')

/**
 * 用途 读取当前宿主应用提供的操作权限，无授权时隐藏受限入口。
 * 参数 无。
 * 返回值 宿主提供的权限判断函数。
 */
export function useReviewPermission() {
  return inject(reviewPermissionKey, () => false)
}
