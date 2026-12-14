<script setup lang="ts">
import { ref } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { Cloud, UserRound, LockKeyhole, Eye, EyeOff, ArrowRight, ShieldCheck } from 'lucide-vue-next'
import { api, useAuth, message } from '../api'
import type { Session } from '../api/types'
const router = useRouter(),
  route = useRoute(),
  auth = useAuth()
const username = ref(''),
  password = ref(''),
  visible = ref(false),
  busy = ref(false),
  error = ref('')
async function login() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const user = await api<Session>('/login', 'POST', {
      username: username.value.trim(),
      password: password.value,
    })
    password.value = ''
    const next = router.options.routes.find((r) => r.path === route.query.next && r.meta?.role === user.role)
    auth.user = user
    await router.replace(next?.path || router.options.routes.find((r) => r.meta?.role === user.role)!.path)
  } catch (e) {
    error.value = message(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <div class="login">
    <div class="visual">
      <div class="brand">
        <b><Cloud /></b>
        MuMu 云管平台
      </div>
      <div class="intro">
        <div class="eyebrow">MUMU CLOUD</div>
        <h1>云手机，随时连接。</h1>
        <p>在浏览器中访问和管理你的 MuMu 实例。</p>
      </div>
      <svg class="art" viewBox="0 0 680 440" fill="none" aria-hidden="true">
        <defs>
          <linearGradient id="rim" x2=".75" y2="1">
            <stop stop-color="#ffffff" />
            <stop offset=".5" stop-color="#83b0ff" />
            <stop offset="1" stop-color="#d8efff" />
          </linearGradient>
          <linearGradient id="glass" x1=".2" y1="0" x2=".7" y2="1">
            <stop stop-color="#91e3ff" />
            <stop offset=".57" stop-color="#648cff" />
            <stop offset="1" stop-color="#4940dc" />
          </linearGradient>
          <linearGradient id="wave" x2="1" y2=".7">
            <stop stop-color="#a5fff5" />
            <stop offset="1" stop-color="#99acff" />
          </linearGradient>
          <clipPath id="screen"><rect width="160" height="289" rx="22" /></clipPath>
          <g id="phone">
            <rect
              x="-9"
              y="-3"
              width="178"
              height="307"
              rx="30"
              fill="#293eb6"
              stroke="#829dff"
              stroke-width="3"
            />
            <rect
              x="-6"
              y="-7"
              width="173"
              height="303"
              rx="28"
              fill="#1e369c"
              stroke="url(#rim)"
              stroke-width="5"
            />
            <g clip-path="url(#screen)">
              <rect width="160" height="290" fill="url(#glass)" />
              <path d="M-28 268 Q-4 90 118 101 T204 4" stroke="#b7efff" stroke-width="54" opacity=".35" />
              <path d="M-30 320 Q30 118 133 154 T185 33" stroke="url(#wave)" stroke-width="55" />
              <path d="M-20 330 Q60 155 143 190 T202 77" stroke="#d5faff" stroke-width="19" opacity=".7" />
              <path d="M16 320 Q63 194 172 222" stroke="#c6bdff" stroke-width="34" opacity=".65" />
            </g>
            <rect x="60" y="8" width="40" height="8" rx="4" fill="#223588" />
            <rect x="54" y="278" width="52" height="3" rx="2" fill="white" />
          </g>
        </defs>
        <g stroke="#cadeff" opacity=".36">
          <ellipse cx="337" cy="341" rx="300" ry="74" />
          <ellipse cx="337" cy="341" rx="233" ry="54" stroke-dasharray="5 8" />
          <ellipse cx="337" cy="341" rx="171" ry="36" />
        </g>
        <use href="#phone" transform="matrix(.73 .19 -.14 .73 138 76)" opacity=".52" />
        <use href="#phone" transform="matrix(.73 -.19 .14 .73 423 105)" opacity=".62" />
        <use href="#phone" transform="matrix(1.04 -.25 .17 1.05 233 60)" />
        <g stroke="#fff" stroke-width="3" stroke-linecap="round">
          <path d="M99 92h20m-10-10v20M545 302h21m-10-10v20M443 35h12m-6-6v12" />
        </g>
        <circle cx="157" cy="383" r="6" fill="#a6fff6" />
        <circle cx="625" cy="173" r="4" fill="white" />
      </svg>
    </div>
    <section class="access">
      <form class="stack" @submit.prevent="login">
        <div class="brand">
          <b><Cloud /></b>
          MuMu 云管平台
        </div>
        <h1>登录控制台</h1>
        <p>使用你的平台账号继续</p>
        <label>
          账号
          <div class="field">
            <UserRound />
            <input
              v-model="username"
              autocomplete="username"
              required
              maxlength="80"
              placeholder="请输入账号"
              autofocus
            />
          </div>
        </label>
        <label>
          密码
          <div class="field">
            <LockKeyhole />
            <input
              v-model="password"
              autocomplete="current-password"
              :type="visible ? 'text' : 'password'"
              required
              maxlength="256"
              placeholder="请输入密码"
            />
            <button type="button" :aria-label="visible ? '隐藏密码' : '显示密码'" @click="visible = !visible">
              <EyeOff v-if="visible" />
              <Eye v-else />
            </button>
          </div>
        </label>
        <p v-if="error" role="alert" class="error">{{ error }}</p>
        <button class="primary" :disabled="busy">
          {{ busy ? '正在登录…' : '登录' }}
          <ArrowRight />
        </button>
        <small>
          <ShieldCheck />
          账号由平台管理员提供
        </small>
      </form>
    </section>
  </div>
</template>
