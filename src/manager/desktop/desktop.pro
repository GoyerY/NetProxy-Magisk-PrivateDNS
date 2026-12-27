# Shrink dependencies only. Keep application state, serializers and the JBR bridge intact.
-keep class com.fanjv.netproxy.** { *; }
-keep class com.jetbrains.** { *; }
-keepclassmembers enum * {
    public static **[] values();
    public static ** valueOf(java.lang.String);
}

# OkHttp optional backends not included in the bundled JBR.
-dontwarn okhttp3.internal.graal.**
-dontwarn org.bouncycastle.jsse.**,org.conscrypt.**,org.openjsse.**

# Windows FFM uses signature-polymorphic invoke/invokeExact calls.
-dontwarn java.lang.invoke.MethodHandle
