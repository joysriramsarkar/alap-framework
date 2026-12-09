//go:build ignore

/*
 * Real Vulkan window-system / swapchain present proof for Alap.
 *
 * This is a deliberately small, bounded slice: it creates a real XCB window,
 * a real VkSurfaceKHR through VK_KHR_xcb_surface, a real VkSwapchainKHR under
 * VK_KHR_swapchain, acquires an image, clears it through a render pass, presents
 * it, and waits for the GPU/present queue. It does not render text or a UI.
 *
 * Exit codes:
 *   0  success (deterministic summary printed on stdout)
 *   1  real failure (diagnostic prefixed with "vulkan-error:" on stderr)
 *   77 environment unavailable (diagnostic prefixed with "vulkan-skip:")
 *
 * Negative mode:
 *   --negative-extension  request a guaranteed-nonexistent instance extension
 *                        and require vkCreateInstance to fail with a clear
 *                        "vulkan-error:" diagnostic.
 */

#ifndef VK_USE_PLATFORM_XCB_KHR
#define VK_USE_PLATFORM_XCB_KHR 1
#endif

#include <vulkan/vulkan.h>
#include <xcb/xcb.h>

#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define SWAPCHAIN_WIDTH 320u
#define SWAPCHAIN_HEIGHT 240u

typedef struct App {
	xcb_connection_t *conn;
	xcb_window_t window;

	VkInstance instance;
	VkSurfaceKHR surface;
	VkPhysicalDevice physical_device;
	VkDevice device;

	uint32_t graphics_family;
	uint32_t present_family;
	VkQueue graphics_queue;
	VkQueue present_queue;

	VkSwapchainKHR swapchain;
	VkRenderPass render_pass;
	VkCommandPool command_pool;
	VkCommandBuffer command_buffer;
	VkFence fence;
	VkSemaphore image_available;
	VkSemaphore render_finished;

	VkImageView *views;
	VkFramebuffer *framebuffers;
	uint32_t view_count;

	VkFormat format;
	VkColorSpaceKHR color_space;
	VkPresentModeKHR present_mode;
	VkExtent2D extent;
	uint32_t image_count;
} App;

static int failf(const char *fmt, ...)
{
	va_list ap;

	fputs("vulkan-error: ", stderr);
	va_start(ap, fmt);
	vfprintf(stderr, fmt, ap);
	va_end(ap);
	fputc('\n', stderr);

	return 1;
}

static int skipf(const char *fmt, ...)
{
	va_list ap;

	fputs("vulkan-skip: ", stderr);
	va_start(ap, fmt);
	vfprintf(stderr, fmt, ap);
	va_end(ap);
	fputc('\n', stderr);

	return 77;
}

static const char *result_name(VkResult result)
{
	switch (result) {
	case VK_SUCCESS:
		return "VK_SUCCESS";
	case VK_NOT_READY:
		return "VK_NOT_READY";
	case VK_TIMEOUT:
		return "VK_TIMEOUT";
	case VK_EVENT_SET:
		return "VK_EVENT_SET";
	case VK_EVENT_RESET:
		return "VK_EVENT_RESET";
	case VK_INCOMPLETE:
		return "VK_INCOMPLETE";
	case VK_ERROR_OUT_OF_HOST_MEMORY:
		return "VK_ERROR_OUT_OF_HOST_MEMORY";
	case VK_ERROR_OUT_OF_DEVICE_MEMORY:
		return "VK_ERROR_OUT_OF_DEVICE_MEMORY";
	case VK_ERROR_INITIALIZATION_FAILED:
		return "VK_ERROR_INITIALIZATION_FAILED";
	case VK_ERROR_DEVICE_LOST:
		return "VK_ERROR_DEVICE_LOST";
	case VK_ERROR_MEMORY_MAP_FAILED:
		return "VK_ERROR_MEMORY_MAP_FAILED";
	case VK_ERROR_LAYER_NOT_PRESENT:
		return "VK_ERROR_LAYER_NOT_PRESENT";
	case VK_ERROR_EXTENSION_NOT_PRESENT:
		return "VK_ERROR_EXTENSION_NOT_PRESENT";
	case VK_ERROR_FEATURE_NOT_PRESENT:
		return "VK_ERROR_FEATURE_NOT_PRESENT";
	case VK_ERROR_INCOMPATIBLE_DRIVER:
		return "VK_ERROR_INCOMPATIBLE_DRIVER";
	case VK_ERROR_TOO_MANY_OBJECTS:
		return "VK_ERROR_TOO_MANY_OBJECTS";
	case VK_ERROR_FORMAT_NOT_SUPPORTED:
		return "VK_ERROR_FORMAT_NOT_SUPPORTED";
	case VK_ERROR_SURFACE_LOST_KHR:
		return "VK_ERROR_SURFACE_LOST_KHR";
	case VK_ERROR_NATIVE_WINDOW_IN_USE_KHR:
		return "VK_ERROR_NATIVE_WINDOW_IN_USE_KHR";
	case VK_SUBOPTIMAL_KHR:
		return "VK_SUBOPTIMAL_KHR";
	case VK_ERROR_OUT_OF_DATE_KHR:
		return "VK_ERROR_OUT_OF_DATE_KHR";
	default:
		return "VK_ERROR_UNKNOWN";
	}
}

static int vk_fail(const char *what, VkResult result)
{
	return failf("%s failed: %s (%d)", what, result_name(result),
		     (int)result);
}

static void format_name(VkFormat format, char *buf, size_t buf_size)
{
	const char *name = NULL;

	switch (format) {
	case VK_FORMAT_B8G8R8A8_UNORM:
		name = "VK_FORMAT_B8G8R8A8_UNORM";
		break;
	case VK_FORMAT_B8G8R8A8_SRGB:
		name = "VK_FORMAT_B8G8R8A8_SRGB";
		break;
	case VK_FORMAT_R8G8B8A8_UNORM:
		name = "VK_FORMAT_R8G8B8A8_UNORM";
		break;
	case VK_FORMAT_R8G8B8A8_SRGB:
		name = "VK_FORMAT_R8G8B8A8_SRGB";
		break;
	case VK_FORMAT_A2B10G10R10_UNORM_PACK32:
		name = "VK_FORMAT_A2B10G10R10_UNORM_PACK32";
		break;
	case VK_FORMAT_A2R10G10B10_UNORM_PACK32:
		name = "VK_FORMAT_A2R10G10B10_UNORM_PACK32";
		break;
	default:
		break;
	}

	if (name != NULL)
		snprintf(buf, buf_size, "%s", name);
	else
		snprintf(buf, buf_size, "VK_FORMAT_%d", (int)format);
}

static void present_mode_name(VkPresentModeKHR mode, char *buf,
			      size_t buf_size)
{
	const char *name = NULL;

	switch (mode) {
	case VK_PRESENT_MODE_IMMEDIATE_KHR:
		name = "VK_PRESENT_MODE_IMMEDIATE_KHR";
		break;
	case VK_PRESENT_MODE_MAILBOX_KHR:
		name = "VK_PRESENT_MODE_MAILBOX_KHR";
		break;
	case VK_PRESENT_MODE_FIFO_KHR:
		name = "VK_PRESENT_MODE_FIFO_KHR";
		break;
	case VK_PRESENT_MODE_FIFO_RELAXED_KHR:
		name = "VK_PRESENT_MODE_FIFO_RELAXED_KHR";
		break;
	default:
		break;
	}

	if (name != NULL)
		snprintf(buf, buf_size, "%s", name);
	else
		snprintf(buf, buf_size, "VK_PRESENT_MODE_%d", (int)mode);
}

static void app_cleanup(App *app)
{
	uint32_t i;

	if (app->device != VK_NULL_HANDLE) {
		vkDeviceWaitIdle(app->device);

		if (app->fence != VK_NULL_HANDLE)
			vkDestroyFence(app->device, app->fence, NULL);
		if (app->image_available != VK_NULL_HANDLE)
			vkDestroySemaphore(app->device, app->image_available,
					   NULL);
		if (app->render_finished != VK_NULL_HANDLE)
			vkDestroySemaphore(app->device, app->render_finished,
					   NULL);

		if (app->framebuffers != NULL) {
			for (i = 0; i < app->view_count; i++) {
				if (app->framebuffers[i] != VK_NULL_HANDLE)
					vkDestroyFramebuffer(app->device,
							     app->framebuffers[i],
							     NULL);
			}
			free(app->framebuffers);
		}

		if (app->views != NULL) {
			for (i = 0; i < app->view_count; i++) {
				if (app->views[i] != VK_NULL_HANDLE)
					vkDestroyImageView(app->device,
							   app->views[i], NULL);
			}
			free(app->views);
		}

		if (app->render_pass != VK_NULL_HANDLE)
			vkDestroyRenderPass(app->device, app->render_pass, NULL);
		if (app->command_pool != VK_NULL_HANDLE)
			vkDestroyCommandPool(app->device, app->command_pool, NULL);
		if (app->swapchain != VK_NULL_HANDLE)
			vkDestroySwapchainKHR(app->device, app->swapchain, NULL);

		vkDestroyDevice(app->device, NULL);
	}

	if (app->instance != VK_NULL_HANDLE && app->surface != VK_NULL_HANDLE)
		vkDestroySurfaceKHR(app->instance, app->surface, NULL);
	if (app->instance != VK_NULL_HANDLE)
		vkDestroyInstance(app->instance, NULL);

	if (app->conn != NULL) {
		if (app->window != XCB_WINDOW_NONE)
			xcb_destroy_window(app->conn, app->window);
		xcb_disconnect(app->conn);
	}
}

static int has_instance_extension(const char *name)
{
	uint32_t count = 0;
	VkExtensionProperties *extensions;
	VkResult result;
	uint32_t i;
	int found = 0;

	result = vkEnumerateInstanceExtensionProperties(NULL, &count, NULL);
	if (result != VK_SUCCESS && result != VK_INCOMPLETE)
		return -1;
	if (count == 0)
		return 0;

	extensions = calloc(count, sizeof(*extensions));
	if (extensions == NULL)
		return -1;

	result = vkEnumerateInstanceExtensionProperties(NULL, &count, extensions);
	if (result == VK_SUCCESS || result == VK_INCOMPLETE) {
		for (i = 0; i < count; i++) {
			if (strcmp(extensions[i].extensionName, name) == 0) {
				found = 1;
				break;
			}
		}
	}

	free(extensions);
	return found;
}

static VkResult create_instance(const char *const *extensions,
				uint32_t extension_count, VkInstance *instance)
{
	VkApplicationInfo app_info = {0};
	VkInstanceCreateInfo create_info = {0};

	app_info.sType = VK_STRUCTURE_TYPE_APPLICATION_INFO;
	app_info.pApplicationName = "alap-vulkan-swapchain-proof";
	app_info.applicationVersion = VK_MAKE_VERSION(1, 0, 0);
	app_info.pEngineName = "alap";
	app_info.engineVersion = VK_MAKE_VERSION(1, 0, 0);
	app_info.apiVersion = VK_API_VERSION_1_0;

	create_info.sType = VK_STRUCTURE_TYPE_INSTANCE_CREATE_INFO;
	create_info.pApplicationInfo = &app_info;
	create_info.enabledExtensionCount = extension_count;
	create_info.ppEnabledExtensionNames = extensions;

	return vkCreateInstance(&create_info, NULL, instance);
}

static int device_has_swapchain(VkPhysicalDevice device)
{
	uint32_t count = 0;
	VkExtensionProperties *extensions;
	VkResult result;
	uint32_t i;
	int found = 0;

	result = vkEnumerateDeviceExtensionProperties(device, NULL, &count, NULL);
	if (result != VK_SUCCESS && result != VK_INCOMPLETE)
		return 0;
	if (count == 0)
		return 0;

	extensions = calloc(count, sizeof(*extensions));
	if (extensions == NULL)
		return 0;

	result = vkEnumerateDeviceExtensionProperties(device, NULL, &count,
						      extensions);
	if (result == VK_SUCCESS || result == VK_INCOMPLETE) {
		for (i = 0; i < count; i++) {
			if (strcmp(extensions[i].extensionName,
				   VK_KHR_SWAPCHAIN_EXTENSION_NAME) == 0) {
				found = 1;
				break;
			}
		}
	}

	free(extensions);
	return found;
}

/* Returns 1 when a usable graphics/present device was found, 0 when the
 * environment has no such device, and -1 on a real Vulkan failure. */
static int pick_device(App *app, xcb_visualid_t visual)
{
	uint32_t device_count = 0;
	VkPhysicalDevice *devices;
	VkResult result;
	uint32_t i;

	result = vkEnumeratePhysicalDevices(app->instance, &device_count, NULL);
	if (result != VK_SUCCESS && result != VK_INCOMPLETE)
		return -1;
	if (device_count == 0)
		return 0;

	devices = calloc(device_count, sizeof(*devices));
	if (devices == NULL)
		return -1;

	result = vkEnumeratePhysicalDevices(app->instance, &device_count,
					    devices);
	if (result != VK_SUCCESS && result != VK_INCOMPLETE) {
		free(devices);
		return -1;
	}

	for (i = 0; i < device_count; i++) {
		uint32_t family_count = 0;
		VkQueueFamilyProperties *families;
		uint32_t f;
		int graphics_family = -1;
		int present_family = -1;

		if (!device_has_swapchain(devices[i]))
			continue;

		vkGetPhysicalDeviceQueueFamilyProperties(devices[i],
							 &family_count, NULL);
		if (family_count == 0)
			continue;

		families = calloc(family_count, sizeof(*families));
		if (families == NULL) {
			free(devices);
			return -1;
		}
		vkGetPhysicalDeviceQueueFamilyProperties(devices[i],
							 &family_count, families);

		/* Prefer one family that supports both graphics and present. */
		for (f = 0; f < family_count; f++) {
			VkBool32 present_support = VK_FALSE;

			if ((families[f].queueFlags & VK_QUEUE_GRAPHICS_BIT) ==
			    0)
				continue;

			present_support =
				vkGetPhysicalDeviceXcbPresentationSupportKHR(
					devices[i], f, app->conn, visual);
			if (present_support != VK_TRUE)
				continue;

			graphics_family = (int)f;
			present_family = (int)f;
			break;
		}

		/* Fall back to separate graphics and present families. */
		if (graphics_family < 0) {
			for (f = 0; f < family_count; f++) {
				if (graphics_family < 0 &&
				    (families[f].queueFlags &
				     VK_QUEUE_GRAPHICS_BIT) != 0)
					graphics_family = (int)f;
				if (present_family < 0 &&
				    vkGetPhysicalDeviceXcbPresentationSupportKHR(
					    devices[i], f, app->conn, visual) ==
					    VK_TRUE)
					present_family = (int)f;
			}
		}

		free(families);

		if (graphics_family >= 0 && present_family >= 0) {
			app->physical_device = devices[i];
			app->graphics_family = (uint32_t)graphics_family;
			app->present_family = (uint32_t)present_family;
			free(devices);
			return 1;
		}
	}

	free(devices);
	return 0;
}

static VkSurfaceFormatKHR pick_surface_format(const VkSurfaceFormatKHR *formats,
					      uint32_t count)
{
	static const VkFormat preferred_formats[] = {
		VK_FORMAT_B8G8R8A8_UNORM,
		VK_FORMAT_R8G8B8A8_UNORM,
		VK_FORMAT_B8G8R8A8_SRGB,
		VK_FORMAT_R8G8B8A8_SRGB,
	};
	VkSurfaceFormatKHR chosen;
	uint32_t i;
	uint32_t p;

	if (count == 1 && formats[0].format == VK_FORMAT_UNDEFINED) {
		chosen.format = VK_FORMAT_B8G8R8A8_UNORM;
		chosen.colorSpace = VK_COLOR_SPACE_SRGB_NONLINEAR_KHR;
		return chosen;
	}

	for (p = 0; p < sizeof(preferred_formats) / sizeof(preferred_formats[0]);
	     p++) {
		for (i = 0; i < count; i++) {
			if (formats[i].format == preferred_formats[p] &&
			    formats[i].colorSpace ==
				    VK_COLOR_SPACE_SRGB_NONLINEAR_KHR)
				return formats[i];
		}
	}

	for (i = 0; i < count; i++) {
		if (formats[i].colorSpace == VK_COLOR_SPACE_SRGB_NONLINEAR_KHR)
			return formats[i];
	}

	return formats[0];
}

static VkPresentModeKHR pick_present_mode(const VkPresentModeKHR *modes,
					  uint32_t count)
{
	static const VkPresentModeKHR preferred_modes[] = {
		VK_PRESENT_MODE_FIFO_KHR,
		VK_PRESENT_MODE_MAILBOX_KHR,
		VK_PRESENT_MODE_IMMEDIATE_KHR,
	};
	uint32_t p;
	uint32_t i;

	for (p = 0; p < sizeof(preferred_modes) / sizeof(preferred_modes[0]);
	     p++) {
		for (i = 0; i < count; i++) {
			if (modes[i] == preferred_modes[p])
				return modes[i];
		}
	}

	return modes[0];
}

int main(int argc, char **argv)
{
	App app = {0};
	int negative_extension = 0;
	int code = 1;
	xcb_screen_t *screen;
	xcb_get_geometry_cookie_t geometry_cookie;
	xcb_get_geometry_reply_t *geometry;
	uint32_t window_values[2];
	const char *instance_extensions[2];
	VkResult result;

	if (argc > 2) {
		return failf("usage: %s [--negative-extension]", argv[0]);
	}
	if (argc == 2) {
		if (strcmp(argv[1], "--negative-extension") == 0) {
			negative_extension = 1;
		} else if (strcmp(argv[1], "--help") == 0) {
			printf("usage: %s [--negative-extension]\n", argv[0]);
			return 0;
		} else {
			return failf("unknown argument: %s", argv[1]);
		}
	}

	if (negative_extension) {
		static const char *const missing_extension =
			"VK_KHR_alap_nonexistent_surface";
		VkInstance probe_instance = VK_NULL_HANDLE;
		const char *extensions[2];
		int present;

		extensions[0] = VK_KHR_SURFACE_EXTENSION_NAME;
		extensions[1] = missing_extension;

		present = has_instance_extension(missing_extension);
		if (present < 0)
			return failf(
				"negative test precondition failed: could not enumerate instance extensions");
		if (present > 0)
			return failf(
				"negative test precondition failed: %s is unexpectedly present",
				missing_extension);

		result = create_instance(extensions, 2, &probe_instance);
		if (result == VK_SUCCESS) {
			vkDestroyInstance(probe_instance, NULL);
			return failf(
				"negative test expected vkCreateInstance to reject %s, but it succeeded",
				missing_extension);
		}

		return failf(
			"negative test: vkCreateInstance rejected unsupported instance extension %s: %s (%d)",
			missing_extension, result_name(result), (int)result);
	}

	{
		const char *display = getenv("DISPLAY");

		if (display == NULL || display[0] == '\0')
			return skipf("DISPLAY is not set; no X11 window server");
	}

	{
		int have_xcb_surface = has_instance_extension(
			VK_KHR_XCB_SURFACE_EXTENSION_NAME);
		int have_surface = has_instance_extension(
			VK_KHR_SURFACE_EXTENSION_NAME);

		if (have_surface <= 0 || have_xcb_surface <= 0)
			return skipf(
				"Vulkan loader does not expose VK_KHR_surface + VK_KHR_xcb_surface");
	}

	app.conn = xcb_connect(NULL, NULL);
	if (app.conn == NULL || xcb_connection_has_error(app.conn) != 0) {
		if (app.conn != NULL)
			xcb_disconnect(app.conn);
		app.conn = NULL;
		return skipf("cannot connect to X11 display from DISPLAY");
	}

	screen = xcb_setup_roots_iterator(xcb_get_setup(app.conn)).data;
	if (screen == NULL) {
		code = skipf("X11 connection has no screen");
		goto cleanup;
	}

	app.window = xcb_generate_id(app.conn);
	window_values[0] = 0x00102030;
	window_values[1] = XCB_EVENT_MASK_EXPOSURE |
			   XCB_EVENT_MASK_STRUCTURE_NOTIFY;
	xcb_create_window(app.conn, XCB_COPY_FROM_PARENT, app.window,
			  screen->root, 0, 0, SWAPCHAIN_WIDTH, SWAPCHAIN_HEIGHT,
			  0, XCB_WINDOW_CLASS_INPUT_OUTPUT,
			  XCB_COPY_FROM_PARENT,
			  XCB_CW_BACK_PIXEL | XCB_CW_EVENT_MASK,
			  window_values);
	xcb_map_window(app.conn, app.window);
	xcb_flush(app.conn);

	/* Round-trip so the window exists and is mapped before Vulkan uses it. */
	geometry_cookie = xcb_get_geometry(app.conn, app.window);
	geometry = xcb_get_geometry_reply(app.conn, geometry_cookie, NULL);
	if (geometry == NULL) {
		code = skipf("X11 window geometry request failed");
		goto cleanup;
	}
	free(geometry);

	instance_extensions[0] = VK_KHR_SURFACE_EXTENSION_NAME;
	instance_extensions[1] = VK_KHR_XCB_SURFACE_EXTENSION_NAME;
	result = create_instance(instance_extensions, 2, &app.instance);
	if (result != VK_SUCCESS) {
		if (result == VK_ERROR_EXTENSION_NOT_PRESENT) {
			code = skipf(
				"Vulkan loader rejected VK_KHR_surface/VK_KHR_xcb_surface");
		} else {
			code = vk_fail("vkCreateInstance", result);
		}
		goto cleanup;
	}

	{
		VkXcbSurfaceCreateInfoKHR surface_info = {0};

		surface_info.sType =
			VK_STRUCTURE_TYPE_XCB_SURFACE_CREATE_INFO_KHR;
		surface_info.connection = app.conn;
		surface_info.window = app.window;

		result = vkCreateXcbSurfaceKHR(app.instance, &surface_info,
					      NULL, &app.surface);
		if (result != VK_SUCCESS) {
			if (result == VK_ERROR_EXTENSION_NOT_PRESENT)
				code = skipf(
					"vkCreateXcbSurfaceKHR is not available in the Vulkan ICD");
			else
				code = vk_fail("vkCreateXcbSurfaceKHR", result);
			goto cleanup;
		}
	}

	{
		int picked = pick_device(&app, screen->root_visual);

		if (picked < 0) {
			code = failf(
				"vkEnumeratePhysicalDevices/queue-family query failed");
			goto cleanup;
		}
		if (picked == 0) {
			code = skipf(
				"no Vulkan physical device with graphics + XCB present support");
			goto cleanup;
		}
	}

	{
		VkDeviceCreateInfo device_info = {0};
		VkDeviceQueueCreateInfo queue_infos[2] = {{0}};
		const float priority = 1.0f;
		uint32_t queue_count = 1;
		const char *device_extensions[] = {
			VK_KHR_SWAPCHAIN_EXTENSION_NAME,
		};

		queue_infos[0].sType =
			VK_STRUCTURE_TYPE_DEVICE_QUEUE_CREATE_INFO;
		queue_infos[0].queueFamilyIndex = app.graphics_family;
		queue_infos[0].queueCount = 1;
		queue_infos[0].pQueuePriorities = &priority;

		if (app.present_family != app.graphics_family) {
			queue_infos[1].sType =
				VK_STRUCTURE_TYPE_DEVICE_QUEUE_CREATE_INFO;
			queue_infos[1].queueFamilyIndex = app.present_family;
			queue_infos[1].queueCount = 1;
			queue_infos[1].pQueuePriorities = &priority;
			queue_count = 2;
		}

		device_info.sType = VK_STRUCTURE_TYPE_DEVICE_CREATE_INFO;
		device_info.queueCreateInfoCount = queue_count;
		device_info.pQueueCreateInfos = queue_infos;
		device_info.enabledExtensionCount = 1;
		device_info.ppEnabledExtensionNames = device_extensions;

		result = vkCreateDevice(app.physical_device, &device_info, NULL,
					&app.device);
		if (result != VK_SUCCESS) {
			code = vk_fail("vkCreateDevice", result);
			goto cleanup;
		}

		vkGetDeviceQueue(app.device, app.graphics_family, 0,
				 &app.graphics_queue);
		vkGetDeviceQueue(app.device, app.present_family, 0,
				 &app.present_queue);
		if (app.graphics_queue == VK_NULL_HANDLE ||
		    app.present_queue == VK_NULL_HANDLE) {
			code = failf("vkGetDeviceQueue returned a null queue");
			goto cleanup;
		}
	}

	{
		VkSurfaceCapabilitiesKHR caps;
		VkSurfaceFormatKHR *formats = NULL;
		VkPresentModeKHR *modes = NULL;
		uint32_t format_count = 0;
		uint32_t mode_count = 0;
		VkSurfaceFormatKHR surface_format;
		VkPresentModeKHR present_mode;
		VkExtent2D extent;
		uint32_t min_image_count;
		VkCompositeAlphaFlagBitsKHR composite_alpha =
			VK_COMPOSITE_ALPHA_OPAQUE_BIT_KHR;
		uint32_t queue_families[2];
		VkSwapchainCreateInfoKHR swapchain_info = {0};

		result = vkGetPhysicalDeviceSurfaceCapabilitiesKHR(
			app.physical_device, app.surface, &caps);
		if (result != VK_SUCCESS) {
			if (result == VK_ERROR_SURFACE_LOST_KHR)
				code = skipf("VkSurfaceKHR was lost");
			else
				code = vk_fail(
					"vkGetPhysicalDeviceSurfaceCapabilitiesKHR",
					result);
			goto cleanup;
		}

		result = vkGetPhysicalDeviceSurfaceFormatsKHR(
			app.physical_device, app.surface, &format_count, NULL);
		if (result != VK_SUCCESS && result != VK_INCOMPLETE) {
			code = vk_fail("vkGetPhysicalDeviceSurfaceFormatsKHR",
				       result);
			goto cleanup;
		}
		if (format_count == 0) {
			code = skipf("VkSurfaceKHR exposes no formats");
			goto cleanup;
		}

		formats = calloc(format_count, sizeof(*formats));
		if (formats == NULL) {
			code = failf("out of memory for surface formats");
			goto cleanup;
		}
		result = vkGetPhysicalDeviceSurfaceFormatsKHR(
			app.physical_device, app.surface, &format_count,
			formats);
		if (result != VK_SUCCESS && result != VK_INCOMPLETE) {
			free(formats);
			code = vk_fail("vkGetPhysicalDeviceSurfaceFormatsKHR",
				       result);
			goto cleanup;
		}
		surface_format = pick_surface_format(formats, format_count);
		free(formats);

		result = vkGetPhysicalDeviceSurfacePresentModesKHR(
			app.physical_device, app.surface, &mode_count, NULL);
		if (result != VK_SUCCESS && result != VK_INCOMPLETE) {
			code = vk_fail(
				"vkGetPhysicalDeviceSurfacePresentModesKHR",
				result);
			goto cleanup;
		}
		if (mode_count == 0) {
			code = skipf("VkSurfaceKHR exposes no present modes");
			goto cleanup;
		}

		modes = calloc(mode_count, sizeof(*modes));
		if (modes == NULL) {
			code = failf("out of memory for present modes");
			goto cleanup;
		}
		result = vkGetPhysicalDeviceSurfacePresentModesKHR(
			app.physical_device, app.surface, &mode_count, modes);
		if (result != VK_SUCCESS && result != VK_INCOMPLETE) {
			free(modes);
			code = vk_fail(
				"vkGetPhysicalDeviceSurfacePresentModesKHR",
				result);
			goto cleanup;
		}
		present_mode = pick_present_mode(modes, mode_count);
		free(modes);

		if ((caps.supportedUsageFlags &
		     VK_IMAGE_USAGE_COLOR_ATTACHMENT_BIT) == 0) {
			code = failf(
				"VkSurfaceKHR does not support COLOR_ATTACHMENT_BIT swapchain images");
			goto cleanup;
		}

		extent = caps.currentExtent;
		if (extent.width == UINT32_MAX) {
			extent.width = SWAPCHAIN_WIDTH;
			extent.height = SWAPCHAIN_HEIGHT;
			if (extent.width < caps.minImageExtent.width)
				extent.width = caps.minImageExtent.width;
			if (extent.width > caps.maxImageExtent.width)
				extent.width = caps.maxImageExtent.width;
			if (extent.height < caps.minImageExtent.height)
				extent.height = caps.minImageExtent.height;
			if (extent.height > caps.maxImageExtent.height)
				extent.height = caps.maxImageExtent.height;
		}
		if (extent.width == 0 || extent.height == 0) {
			code = failf("swapchain extent is zero (%ux%u)",
				     extent.width, extent.height);
			goto cleanup;
		}

		min_image_count = caps.minImageCount + 1;
		if (caps.maxImageCount > 0 &&
		    min_image_count > caps.maxImageCount)
			min_image_count = caps.maxImageCount;
		if (min_image_count < 2) {
			code = failf(
				"surface requires fewer than 2 swapchain images (minImageCount=%u)",
				caps.minImageCount);
			goto cleanup;
		}

		if ((caps.supportedCompositeAlpha &
		     VK_COMPOSITE_ALPHA_OPAQUE_BIT_KHR) == 0) {
			if ((caps.supportedCompositeAlpha &
			     VK_COMPOSITE_ALPHA_INHERIT_BIT_KHR) != 0)
				composite_alpha =
					VK_COMPOSITE_ALPHA_INHERIT_BIT_KHR;
			else if ((caps.supportedCompositeAlpha &
				  VK_COMPOSITE_ALPHA_PRE_MULTIPLIED_BIT_KHR) != 0)
				composite_alpha =
					VK_COMPOSITE_ALPHA_PRE_MULTIPLIED_BIT_KHR;
			else if ((caps.supportedCompositeAlpha &
				  VK_COMPOSITE_ALPHA_POST_MULTIPLIED_BIT_KHR) !=
				 0)
				composite_alpha =
					VK_COMPOSITE_ALPHA_POST_MULTIPLIED_BIT_KHR;
			else {
				code = failf(
					"VkSurfaceKHR supports no composite alpha mode");
				goto cleanup;
			}
		}

		swapchain_info.sType =
			VK_STRUCTURE_TYPE_SWAPCHAIN_CREATE_INFO_KHR;
		swapchain_info.surface = app.surface;
		swapchain_info.minImageCount = min_image_count;
		swapchain_info.imageFormat = surface_format.format;
		swapchain_info.imageColorSpace = surface_format.colorSpace;
		swapchain_info.imageExtent = extent;
		swapchain_info.imageArrayLayers = 1;
		swapchain_info.imageUsage = VK_IMAGE_USAGE_COLOR_ATTACHMENT_BIT;
		swapchain_info.imageSharingMode = VK_SHARING_MODE_EXCLUSIVE;
		swapchain_info.preTransform = caps.currentTransform;
		swapchain_info.compositeAlpha = composite_alpha;
		swapchain_info.presentMode = present_mode;
		swapchain_info.clipped = VK_TRUE;
		swapchain_info.oldSwapchain = VK_NULL_HANDLE;

		if (app.graphics_family != app.present_family) {
			queue_families[0] = app.graphics_family;
			queue_families[1] = app.present_family;
			swapchain_info.imageSharingMode =
				VK_SHARING_MODE_CONCURRENT;
			swapchain_info.queueFamilyIndexCount = 2;
			swapchain_info.pQueueFamilyIndices = queue_families;
		}

		result = vkCreateSwapchainKHR(app.device, &swapchain_info, NULL,
					      &app.swapchain);
		if (result != VK_SUCCESS) {
			code = vk_fail("vkCreateSwapchainKHR", result);
			goto cleanup;
		}

		app.format = surface_format.format;
		app.color_space = surface_format.colorSpace;
		app.present_mode = present_mode;
		app.extent = extent;
	}

	{
		uint32_t image_count = 0;
		VkImage *images;
		VkImageViewCreateInfo view_info = {0};
		VkFramebufferCreateInfo framebuffer_info = {0};
		VkAttachmentDescription attachment = {0};
		VkAttachmentReference color_reference = {0};
		VkSubpassDescription subpass = {0};
		VkSubpassDependency dependency = {0};
		VkRenderPassCreateInfo render_pass_info = {0};
		VkCommandPoolCreateInfo pool_info = {0};
		VkCommandBufferAllocateInfo command_info = {0};
		VkSemaphoreCreateInfo semaphore_info = {0};
		VkFenceCreateInfo fence_info = {0};
		uint32_t i;

		result = vkGetSwapchainImagesKHR(app.device, app.swapchain,
						 &image_count, NULL);
		if (result != VK_SUCCESS && result != VK_INCOMPLETE) {
			code = vk_fail("vkGetSwapchainImagesKHR", result);
			goto cleanup;
		}
		if (image_count < 2) {
			code = failf(
				"vkGetSwapchainImagesKHR returned %u images; at least 2 are required",
				image_count);
			goto cleanup;
		}

		images = calloc(image_count, sizeof(*images));
		if (images == NULL) {
			code = failf("out of memory for swapchain images");
			goto cleanup;
		}
		result = vkGetSwapchainImagesKHR(app.device, app.swapchain,
						 &image_count, images);
		if (result != VK_SUCCESS && result != VK_INCOMPLETE) {
			free(images);
			code = vk_fail("vkGetSwapchainImagesKHR", result);
			goto cleanup;
		}
		app.image_count = image_count;

		app.views = calloc(image_count, sizeof(*app.views));
		if (app.views == NULL) {
			free(images);
			code = failf("out of memory for image views");
			goto cleanup;
		}
		app.view_count = image_count;

		view_info.sType = VK_STRUCTURE_TYPE_IMAGE_VIEW_CREATE_INFO;
		view_info.viewType = VK_IMAGE_VIEW_TYPE_2D;
		view_info.format = app.format;
		view_info.components.r = VK_COMPONENT_SWIZZLE_IDENTITY;
		view_info.components.g = VK_COMPONENT_SWIZZLE_IDENTITY;
		view_info.components.b = VK_COMPONENT_SWIZZLE_IDENTITY;
		view_info.components.a = VK_COMPONENT_SWIZZLE_IDENTITY;
		view_info.subresourceRange.aspectMask =
			VK_IMAGE_ASPECT_COLOR_BIT;
		view_info.subresourceRange.baseMipLevel = 0;
		view_info.subresourceRange.levelCount = 1;
		view_info.subresourceRange.baseArrayLayer = 0;
		view_info.subresourceRange.layerCount = 1;

		for (i = 0; i < image_count; i++) {
			view_info.image = images[i];
			result = vkCreateImageView(app.device, &view_info, NULL,
						   &app.views[i]);
			if (result != VK_SUCCESS) {
				free(images);
				code = vk_fail("vkCreateImageView", result);
				goto cleanup;
			}
		}
		free(images);

		attachment.format = app.format;
		attachment.samples = VK_SAMPLE_COUNT_1_BIT;
		attachment.loadOp = VK_ATTACHMENT_LOAD_OP_CLEAR;
		attachment.storeOp = VK_ATTACHMENT_STORE_OP_STORE;
		attachment.stencilLoadOp = VK_ATTACHMENT_LOAD_OP_DONT_CARE;
		attachment.stencilStoreOp = VK_ATTACHMENT_STORE_OP_DONT_CARE;
		attachment.initialLayout = VK_IMAGE_LAYOUT_UNDEFINED;
		attachment.finalLayout = VK_IMAGE_LAYOUT_PRESENT_SRC_KHR;

		color_reference.attachment = 0;
		color_reference.layout = VK_IMAGE_LAYOUT_COLOR_ATTACHMENT_OPTIMAL;

		subpass.pipelineBindPoint = VK_PIPELINE_BIND_POINT_GRAPHICS;
		subpass.colorAttachmentCount = 1;
		subpass.pColorAttachments = &color_reference;

		dependency.srcSubpass = VK_SUBPASS_EXTERNAL;
		dependency.dstSubpass = 0;
		dependency.srcStageMask =
			VK_PIPELINE_STAGE_COLOR_ATTACHMENT_OUTPUT_BIT;
		dependency.dstStageMask =
			VK_PIPELINE_STAGE_COLOR_ATTACHMENT_OUTPUT_BIT;
		dependency.srcAccessMask = 0;
		dependency.dstAccessMask = VK_ACCESS_COLOR_ATTACHMENT_WRITE_BIT;

		render_pass_info.sType =
			VK_STRUCTURE_TYPE_RENDER_PASS_CREATE_INFO;
		render_pass_info.attachmentCount = 1;
		render_pass_info.pAttachments = &attachment;
		render_pass_info.subpassCount = 1;
		render_pass_info.pSubpasses = &subpass;
		render_pass_info.dependencyCount = 1;
		render_pass_info.pDependencies = &dependency;

		result = vkCreateRenderPass(app.device, &render_pass_info, NULL,
					    &app.render_pass);
		if (result != VK_SUCCESS) {
			code = vk_fail("vkCreateRenderPass", result);
			goto cleanup;
		}

		app.framebuffers =
			calloc(image_count, sizeof(*app.framebuffers));
		if (app.framebuffers == NULL) {
			code = failf("out of memory for framebuffers");
			goto cleanup;
		}

		framebuffer_info.sType =
			VK_STRUCTURE_TYPE_FRAMEBUFFER_CREATE_INFO;
		framebuffer_info.renderPass = app.render_pass;
		framebuffer_info.attachmentCount = 1;
		framebuffer_info.width = app.extent.width;
		framebuffer_info.height = app.extent.height;
		framebuffer_info.layers = 1;

		for (i = 0; i < image_count; i++) {
			framebuffer_info.pAttachments = &app.views[i];
			result = vkCreateFramebuffer(
				app.device, &framebuffer_info, NULL,
				&app.framebuffers[i]);
			if (result != VK_SUCCESS) {
				code = vk_fail("vkCreateFramebuffer", result);
				goto cleanup;
			}
		}

		pool_info.sType = VK_STRUCTURE_TYPE_COMMAND_POOL_CREATE_INFO;
		pool_info.flags = VK_COMMAND_POOL_CREATE_RESET_COMMAND_BUFFER_BIT;
		pool_info.queueFamilyIndex = app.graphics_family;
		result = vkCreateCommandPool(app.device, &pool_info, NULL,
					     &app.command_pool);
		if (result != VK_SUCCESS) {
			code = vk_fail("vkCreateCommandPool", result);
			goto cleanup;
		}

		command_info.sType =
			VK_STRUCTURE_TYPE_COMMAND_BUFFER_ALLOCATE_INFO;
		command_info.commandPool = app.command_pool;
		command_info.level = VK_COMMAND_BUFFER_LEVEL_PRIMARY;
		command_info.commandBufferCount = 1;
		result = vkAllocateCommandBuffers(app.device, &command_info,
						  &app.command_buffer);
		if (result != VK_SUCCESS) {
			code = vk_fail("vkAllocateCommandBuffers", result);
			goto cleanup;
		}

		semaphore_info.sType =
			VK_STRUCTURE_TYPE_SEMAPHORE_CREATE_INFO;
		result = vkCreateSemaphore(app.device, &semaphore_info, NULL,
					   &app.image_available);
		if (result != VK_SUCCESS) {
			code = vk_fail("vkCreateSemaphore(image_available)",
				       result);
			goto cleanup;
		}
		result = vkCreateSemaphore(app.device, &semaphore_info, NULL,
					   &app.render_finished);
		if (result != VK_SUCCESS) {
			code = vk_fail("vkCreateSemaphore(render_finished)",
				       result);
			goto cleanup;
		}

		fence_info.sType = VK_STRUCTURE_TYPE_FENCE_CREATE_INFO;
		result = vkCreateFence(app.device, &fence_info, NULL,
				       &app.fence);
		if (result != VK_SUCCESS) {
			code = vk_fail("vkCreateFence", result);
			goto cleanup;
		}
	}

	{
		uint32_t image_index = 0;
		VkCommandBufferBeginInfo begin_info = {0};
		VkClearValue clear_value;
		VkRenderPassBeginInfo render_pass_begin = {0};
		VkPipelineStageFlags wait_stage =
			VK_PIPELINE_STAGE_COLOR_ATTACHMENT_OUTPUT_BIT;
		VkSubmitInfo submit_info = {0};
		VkPresentInfoKHR present_info = {0};
		char format_buf[64];
		char mode_buf[64];

		result = vkAcquireNextImageKHR(app.device, app.swapchain,
					       UINT64_MAX,
					       app.image_available,
					       VK_NULL_HANDLE, &image_index);
		if (result != VK_SUCCESS && result != VK_SUBOPTIMAL_KHR) {
			code = vk_fail("vkAcquireNextImageKHR", result);
			goto cleanup;
		}

		begin_info.sType =
			VK_STRUCTURE_TYPE_COMMAND_BUFFER_BEGIN_INFO;
		begin_info.flags =
			VK_COMMAND_BUFFER_USAGE_ONE_TIME_SUBMIT_BIT;
		result = vkBeginCommandBuffer(app.command_buffer, &begin_info);
		if (result != VK_SUCCESS) {
			code = vk_fail("vkBeginCommandBuffer", result);
			goto cleanup;
		}

		clear_value.color.float32[0] = 0.0625f;
		clear_value.color.float32[1] = 0.125f;
		clear_value.color.float32[2] = 0.1875f;
		clear_value.color.float32[3] = 1.0f;

		render_pass_begin.sType =
			VK_STRUCTURE_TYPE_RENDER_PASS_BEGIN_INFO;
		render_pass_begin.renderPass = app.render_pass;
		render_pass_begin.framebuffer =
			app.framebuffers[image_index];
		render_pass_begin.renderArea.offset.x = 0;
		render_pass_begin.renderArea.offset.y = 0;
		render_pass_begin.renderArea.extent = app.extent;
		render_pass_begin.clearValueCount = 1;
		render_pass_begin.pClearValues = &clear_value;

		vkCmdBeginRenderPass(app.command_buffer, &render_pass_begin,
				     VK_SUBPASS_CONTENTS_INLINE);
		vkCmdEndRenderPass(app.command_buffer);

		result = vkEndCommandBuffer(app.command_buffer);
		if (result != VK_SUCCESS) {
			code = vk_fail("vkEndCommandBuffer", result);
			goto cleanup;
		}

		submit_info.sType = VK_STRUCTURE_TYPE_SUBMIT_INFO;
		submit_info.waitSemaphoreCount = 1;
		submit_info.pWaitSemaphores = &app.image_available;
		submit_info.pWaitDstStageMask = &wait_stage;
		submit_info.commandBufferCount = 1;
		submit_info.pCommandBuffers = &app.command_buffer;
		submit_info.signalSemaphoreCount = 1;
		submit_info.pSignalSemaphores = &app.render_finished;

		result = vkQueueSubmit(app.graphics_queue, 1, &submit_info,
				       app.fence);
		if (result != VK_SUCCESS) {
			code = vk_fail("vkQueueSubmit", result);
			goto cleanup;
		}

		result = vkWaitForFences(app.device, 1, &app.fence, VK_TRUE,
					 10ULL * 1000ULL * 1000ULL * 1000ULL);
		if (result != VK_SUCCESS) {
			code = vk_fail("vkWaitForFences", result);
			goto cleanup;
		}

		present_info.sType = VK_STRUCTURE_TYPE_PRESENT_INFO_KHR;
		present_info.waitSemaphoreCount = 1;
		present_info.pWaitSemaphores = &app.render_finished;
		present_info.swapchainCount = 1;
		present_info.pSwapchains = &app.swapchain;
		present_info.pImageIndices = &image_index;

		result = vkQueuePresentKHR(app.present_queue, &present_info);
		if (result != VK_SUCCESS && result != VK_SUBOPTIMAL_KHR) {
			code = vk_fail("vkQueuePresentKHR", result);
			goto cleanup;
		}

		result = vkQueueWaitIdle(app.present_queue);
		if (result != VK_SUCCESS) {
			code = vk_fail("vkQueueWaitIdle(present queue)",
				       result);
			goto cleanup;
		}

		format_name(app.format, format_buf, sizeof(format_buf));
		present_mode_name(app.present_mode, mode_buf, sizeof(mode_buf));
		printf("vulkan-swapchain-ok size=%ux%u format=%s present_mode=%s images=%u queue_family=%u\n",
		       app.extent.width, app.extent.height, format_buf, mode_buf,
		       app.image_count, app.graphics_family);
		fflush(stdout);

		code = 0;
	}

cleanup:
	app_cleanup(&app);
	return code;
}
